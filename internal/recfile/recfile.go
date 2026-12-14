// Package recfile implements the .mcrec recording format.
//
// A recording is a small uncompressed header followed by a zstd stream of records:
//
//	magic   "MCREPLAY"           8 bytes
//	version uint16 (LE)          format version
//	metaLen uint32 (LE)          length of the JSON metadata
//	meta    JSON                 Meta
//	zstd stream of records:
//	  uvarint  delta time since previous record, in microseconds
//	  byte     kind (KindClientbound, KindServerbound, KindResourcePack, KindMarker)
//	  uvarint  packet id (0 for non-packet records)
//	  uvarint  payload length
//	  payload
//
// Packets are stored raw (header stripped, payload as sent on the wire after decompression and
// decryption), so a recording can be decoded again later by a newer version of the tool. A recording
// that was cut off (crash, kill) stays readable up to the last complete record.
package recfile

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	magic         = "MCREPLAY"
	formatVersion = 1
)

// Kind is the type of a record.
type Kind byte

const (
	// KindClientbound is a packet sent by the server to the client.
	KindClientbound Kind = iota
	// KindServerbound is a packet sent by the client to the server.
	KindServerbound
	// KindResourcePack holds a resource pack the server sent: JSON PackHeader, a 0 byte, then the zip.
	KindResourcePack
	// KindMarker is a user marker (e.g. "highlight") with a UTF-8 text payload.
	KindMarker
)

func (k Kind) String() string {
	switch k {
	case KindClientbound:
		return "S→C"
	case KindServerbound:
		return "C→S"
	case KindResourcePack:
		return "pack"
	case KindMarker:
		return "marker"
	}
	return fmt.Sprintf("kind(%d)", byte(k))
}

// Meta describes a recording.
type Meta struct {
	FormatVersion int       `json:"format_version"`
	Protocol      int32     `json:"protocol"`
	GameVersion   string    `json:"game_version"`
	Server        string    `json:"server"`
	PlayerName    string    `json:"player_name"`
	Started       time.Time `json:"started"`
	Recorder      string    `json:"recorder"`
	Note          string    `json:"note,omitempty"`
}

// PackHeader precedes the zip data of a KindResourcePack record.
type PackHeader struct {
	UUID       string `json:"uuid"`
	Version    string `json:"version"`
	Name       string `json:"name"`
	ContentKey string `json:"content_key,omitempty"`
}

// Record is one entry of a recording.
type Record struct {
	// Time is the time since the start of the recording.
	Time     time.Duration
	Kind     Kind
	PacketID uint32
	Payload  []byte
}

// Writer writes a recording. It is safe for concurrent use.
type Writer struct {
	mu     sync.Mutex
	start  time.Time
	last   time.Duration
	under  io.WriteCloser
	zw     *zstd.Encoder
	buf    []byte
	closed bool
	count  int
	bytes  int64
}

// Create writes the header to w and returns a Writer. Close closes w.
func Create(w io.WriteCloser, meta Meta) (*Writer, error) {
	meta.FormatVersion = formatVersion
	if meta.Started.IsZero() {
		meta.Started = time.Now()
	}
	js, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	hdr := make([]byte, 0, len(magic)+6+len(js))
	hdr = append(hdr, magic...)
	hdr = binary.LittleEndian.AppendUint16(hdr, formatVersion)
	hdr = binary.LittleEndian.AppendUint32(hdr, uint32(len(js)))
	hdr = append(hdr, js...)
	if _, err := w.Write(hdr); err != nil {
		return nil, err
	}
	zw, err := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	return &Writer{start: time.Now(), under: w, zw: zw}, nil
}

// Elapsed returns the time since the recording started.
func (w *Writer) Elapsed() time.Duration { return time.Since(w.start) }

// Write appends a record stamped with the current time.
func (w *Writer) Write(kind Kind, packetID uint32, payload []byte) error {
	return w.WriteAt(time.Since(w.start), kind, packetID, payload)
}

// WriteAt appends a record with an explicit timestamp. Timestamps are clamped to be monotonic.
func (w *Writer) WriteAt(t time.Duration, kind Kind, packetID uint32, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("recfile: write on closed writer")
	}
	if t < w.last {
		t = w.last
	}
	delta := uint64((t - w.last) / time.Microsecond)
	w.last += time.Duration(delta) * time.Microsecond
	b := w.buf[:0]
	b = binary.AppendUvarint(b, delta)
	b = append(b, byte(kind))
	b = binary.AppendUvarint(b, uint64(packetID))
	b = binary.AppendUvarint(b, uint64(len(payload)))
	w.buf = b
	if _, err := w.zw.Write(b); err != nil {
		return err
	}
	if _, err := w.zw.Write(payload); err != nil {
		return err
	}
	w.count++
	w.bytes += int64(len(payload))
	return nil
}

// Flush flushes compressed data to the underlying writer, so that the file is readable up to here.
func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	return w.zw.Flush()
}

// Stats returns the number of records and payload bytes written.
func (w *Writer) Stats() (int, int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.count, w.bytes
}

// Close finishes the stream and closes the underlying writer.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	err := w.zw.Close()
	if cerr := w.under.Close(); err == nil {
		err = cerr
	}
	return err
}

// Reader reads a recording sequentially.
type Reader struct {
	Meta Meta
	zr   *zstd.Decoder
	br   *bufio.Reader
	t    time.Duration
}

// Open reads the header from r and returns a Reader positioned at the first record.
func Open(r io.Reader) (*Reader, error) {
	hdr := make([]byte, len(magic)+6)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, fmt.Errorf("recfile: read header: %w", err)
	}
	if string(hdr[:len(magic)]) != magic {
		return nil, errors.New("recfile: not a .mcrec file")
	}
	ver := binary.LittleEndian.Uint16(hdr[len(magic):])
	if ver > formatVersion {
		return nil, fmt.Errorf("recfile: format version %d is newer than supported (%d)", ver, formatVersion)
	}
	js := make([]byte, binary.LittleEndian.Uint32(hdr[len(magic)+2:]))
	if _, err := io.ReadFull(r, js); err != nil {
		return nil, fmt.Errorf("recfile: read metadata: %w", err)
	}
	rd := &Reader{}
	if err := json.Unmarshal(js, &rd.Meta); err != nil {
		return nil, fmt.Errorf("recfile: decode metadata: %w", err)
	}
	zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(1<<31))
	if err != nil {
		return nil, err
	}
	rd.zr = zr
	rd.br = bufio.NewReaderSize(zr, 1<<16)
	return rd, nil
}

// Next returns the next record. It returns io.EOF at the end of the recording, including when the
// recording was cut off in the middle of a record.
func (r *Reader) Next() (Record, error) {
	delta, err := binary.ReadUvarint(r.br)
	if err != nil {
		return Record{}, eof(err)
	}
	kind, err := r.br.ReadByte()
	if err != nil {
		return Record{}, eof(err)
	}
	id, err := binary.ReadUvarint(r.br)
	if err != nil {
		return Record{}, eof(err)
	}
	n, err := binary.ReadUvarint(r.br)
	if err != nil {
		return Record{}, eof(err)
	}
	if n > 1<<30 {
		return Record{}, fmt.Errorf("recfile: record too large (%d bytes)", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r.br, payload); err != nil {
		return Record{}, eof(err)
	}
	r.t += time.Duration(delta) * time.Microsecond
	return Record{Time: r.t, Kind: Kind(kind), PacketID: uint32(id), Payload: payload}, nil
}

// Close releases the decoder.
func (r *Reader) Close() { r.zr.Close() }

func eof(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, zstd.ErrMagicMismatch) {
		return io.EOF
	}
	// A truncated zstd frame surfaces as a decoder error; treat it as the end of the recording.
	return io.EOF
}
