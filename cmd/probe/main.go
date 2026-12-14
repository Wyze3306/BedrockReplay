// Command probe prints replay state at a time, for debugging.
package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/Wyze3306/BedrockReplay/internal/world"
)

func main() {
	rp, err := world.Open(os.Args[1])
	if err != nil {
		panic(err)
	}
	t, _ := time.ParseDuration(os.Args[2])
	if err := rp.AdvanceTo(t); err != nil {
		panic(err)
	}
	s := rp.State
	fmt.Printf("dur=%s cols=%d ents=%d players=%d time=%.0f dim=%+v hashes=%v\n", rp.Duration, len(s.Columns), len(s.Entities), len(s.Players), s.TimeOfDay(), s.Dim, s.StartGame.UseBlockNetworkIDHashes)
	for _, e := range s.Entities {
		p := e.PoseAt(t)
		fmt.Printf("  ent %d %s name=%q pos=%v yaw=%.0f\n", e.RuntimeID, e.Type, e.Name, p.Pos, p.Yaw)
	}
	if len(os.Args) > 4 {
		x, _ := strconv.Atoi(os.Args[3])
		z, _ := strconv.Atoi(os.Args[4])
		for y := -52; y >= -63; y-- {
			for dx := 0; dx < 10; dx++ {
				st := s.Palette.States[s.Block(x+dx, y, z)]
				fmt.Printf("%-14.14s ", st.Short())
			}
			fmt.Printf(" y=%d\n", y)
		}
	}
}
