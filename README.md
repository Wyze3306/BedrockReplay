# mcreplay — enregistrer une session Minecraft Bedrock, la rejouer, la filmer

`mcreplay` enregistre **tous les packets** échangés entre ton jeu et un serveur Minecraft Bedrock,
puis les rejoue pour en faire des vidéos :

- **sans GPU** : un moteur de rendu logiciel (CPU) qui sort directement un MP4, avec une caméra libre
  (première personne, troisième personne, orbite, plan fixe, trajectoire à images clés, ou un
  « réalisateur » automatique qui suit l'action) ;
- **dans le vrai jeu** : un serveur de replay que tu rejoins en spectateur pour revoir la session avec
  le rendu officiel (shaders, RTX, packs de textures…), avec pause, ralenti, saut dans le temps et
  des caméras scriptées.

L'enregistrement se fait une seule fois pendant que tu joues normalement. Tu choisis ensuite les angles
et le ralenti, autant de fois que tu veux, sans retourner sur le serveur.

```
 Minecraft (toi) ──► mcreplay record (proxy) ──► serveur (ex. Linesia)
                            │
                            ▼
                     session.mcrec  (tous les packets, horodatés, compressés zstd)
                       │                     │
                       ▼                     ▼
             mcreplay render           mcreplay serve
             (vidéo MP4, CPU)          (replay dans le vrai jeu)
```

Version du jeu : Minecraft Bedrock **1.26.70** (protocole 2259), via
[gophertunnel](https://github.com/Sandertv/gophertunnel).

## Installation

```sh
go install github.com/Wyze3306/BedrockReplay/cmd/mcreplay@latest   # ou : go build ./cmd/mcreplay
mcreplay assets        # télécharge le pack de ressources vanilla (~60 Mo) pour le rendu CPU
```

Il faut aussi `ffmpeg` dans le PATH pour sortir des vidéos. Sans ffmpeg, on peut exporter une suite
de PNG.

## 1. Enregistrer

```sh
mcreplay record -server play.exemple.fr:19132
```

- La première fois, il faut se connecter à un compte Microsoft (code à entrer sur microsoft.com/link).
  Le jeton est gardé dans `~/.config/mcreplay/xbox-token.json`. Le proxy se connecte au serveur avec
  **ton** compte, comme ton jeu le ferait.
- Dans Minecraft, ajoute le serveur `IP-du-PC:19132` (ou `127.0.0.1:19132` sur la même machine) et
  rejoins-le. Tu joues normalement : tout passe par le proxy et tout est enregistré.
- Tape `!mark nom` dans le chat pour poser un **marqueur** (ex. `!mark kill`). Ce message n'est pas
  envoyé au serveur. Les marqueurs servent ensuite à couper la vidéo (`-from kill`).
- Les packs de ressources du serveur (y compris chiffrés, avec leur clé) sont gardés dans
  l'enregistrement, pour que le rendu utilise les textures du serveur.
- `-offline` sert pour un serveur local sans authentification. `-o fichier.mcrec` choisit le nom.

`mcreplay info session.mcrec` affiche la durée, les marqueurs et les statistiques de packets.

## 2. Faire une vidéo sans GPU

```sh
mcreplay render session.mcrec -o video.mp4                       # réalisateur automatique
mcreplay render session.mcrec -camera third:Pseudo -from 1:20 -to 1:45 -o fight.mp4
mcreplay render session.mcrec -camera orbit:Pseudo:6:20 -speed 0.25 -o ralenti.mp4
mcreplay render session.mcrec -camera pov -at kill -o image.png  # une seule image
```

| Caméra (`-camera`) | Effet |
|---|---|
| `auto` | réalisateur : analyse toute la session, choisit le joueur le plus actif (combat, coups, déplacements, joueurs proches), varie les plans et **coupe juste avant l'action** grâce à la pré-analyse |
| `pov[:joueur]` | première personne (par défaut celui qui a enregistré) |
| `third[:joueur[:distance]]` | troisième personne, de dos, lissée, ne traverse pas les murs |
| `front[:joueur[:distance]]` | troisième personne, de face |
| `orbit[:joueur[:rayon[:secondes par tour]]]` | tourne autour du joueur |
| `fixed:x,y,z[,yaw,pitch]` | plan fixe |
| `path:cam.json` | trajectoire à images clés (spline Catmull-Rom) |

Exemple de `cam.json` (le temps est en secondes depuis le début de l'enregistrement, et `look_at` vise
un joueur au lieu d'un angle fixe) :

```json
[
  {"t": 10, "pos": [100, 80, 200], "yaw": 0,  "pitch": 20, "fov": 70},
  {"t": 14, "pos": [110, 75, 210], "look_at": "Pseudo"},
  {"t": 20, "pos": [130, 90, 205], "yaw": 90, "pitch": 30, "fov": 50, "roll": 5}
]
```

Options utiles : `-size 1920x1080`, `-fps 60`, `-ssaa 2` (anti-aliasing 4×), `-distance 12`
(chunks), `-fov 70`, `-speed 0.5`, `-chat` (affiche le chat), `-no-names`, `-audio musique.mp3`,
`-pack mon_pack.mcpack`, `-crf 18`. Sortie `.mp4`/`.mkv` (H.264), `.webm` (VP9), `.gif`, ou un
dossier `frames/` (PNG).

Vitesse mesurée : environ **10 images/s en 720p avec SSAA 2×** sur 4 cœurs CPU, sans aucun GPU.

### Ce que le rendu CPU sait faire

- Blocs pleins, transparents et découpés, plantes, liquides avec hauteur, escaliers, dalles,
  barrières, murs, vitres, portes, trappes, torches, lanternes, lits, coffres… Les blocs inconnus
  s'affichent en damier.
- Couleur des biomes (herbe, feuillage, eau), lumière du ciel et des blocs (propagation), occlusion
  ambiante, brouillard, cycle jour/nuit, soleil et lune, textures animées, mipmaps.
- Joueurs avec leur **vrai skin** et leur géométrie (y compris les skins à géométrie personnalisée),
  animations de marche, de regard, de coup et d'accroupissement, teinte rouge quand ils prennent un
  coup, chute à la mort, pseudos. Mobs avec leurs modèles vanilla, objets au sol.

Pas encore fait : armures et objets tenus en main affichés sur le modèle, particules, entités de
blocs (texte des pancartes…), nuages, ombres portées.

## 3. Revoir la session dans le vrai jeu

```sh
mcreplay serve session.mcrec          # puis rejoindre IP-du-PC:19133 dans Minecraft
```

Tu arrives en **spectateur** dans le monde enregistré. Les autres joueurs, les mobs, les blocs posés
ou cassés, le chat et la météo rejouent exactement comme dans la session. Le joueur qui a enregistré
apparaît comme un joueur normal. Commandes dans le chat :

| Commande | Effet |
|---|---|
| `!pause`, `!play` | pause / lecture |
| `!speed 0.25` | ralenti ou accéléré (0,05 à 16) |
| `!seek 1:30`, `!seek +10`, `!seek -5`, `!seek kill` | aller à un temps ou à un marqueur (en arrière aussi) |
| `!back`, `!fwd` | 10 s en arrière / en avant |
| `!tp` | se téléporter sur le joueur enregistré |
| `!cam auto` / `pov` / `third:Pseudo` / `orbit` / `path:cam.json` | pilote la caméra du jeu avec les mêmes modes que le rendu CPU |
| `!cam off` | caméra libre |
| `!markers`, `!help` | |

Une barre en bas de l'écran affiche le temps, la vitesse et la caméra. Pour filmer, il suffit
d'utiliser OBS (ou l'enregistreur de Windows) sur le jeu pendant que `!cam auto` réalise le plan.

## Banc de test sans serveur en ligne

`testbench/` contient un serveur local ([Dragonfly](https://github.com/df-mc/dragonfly)) qui
construit une petite scène (maison, arbres, mare, mur de laine), et des bots scriptés qui marchent,
sautent, s'accroupissent et frappent. Ils envoient de vrais packets, y compris les demandes de
sous-chunks comme le vrai client.

```sh
SKINS=~/.cache/mcreplay/vanilla/textures/entity testbench/record-demo.sh demo.mcrec 20
mcreplay render demo.mcrec -o demo.mp4
```

Toute la chaîne a été vérifiée ainsi : enregistrement, rendu vidéo, et `serve` rejoué par un bot
lui-même enregistré à travers le proxy. Le « replay du replay » redonne la même scène aux mêmes
positions, y compris après un `!seek` en arrière.

## Limites, honnêtement

- **Testé seulement en local** (Dragonfly + bots gophertunnel). Rien n'a été testé avec un vrai
  client Minecraft, un vrai compte Xbox, ni sur un vrai serveur comme Linesia. Chaque mise à jour du
  jeu demande de mettre à jour gophertunnel, sinon la connexion est refusée.
- **Anti-cheat** : le proxy est un intermédiaire transparent, il n'invente aucun packet de jeu. Il
  peut quand même changer légèrement la latence. Lis le règlement du serveur avant d'enregistrer :
  certains interdisent les proxys.
- On ne voit que ce que le serveur a envoyé : les chunks autour du joueur qui enregistre et les
  entités proches. Pour filmer un combat lointain, il faut avoir été assez près.
- Les serveurs qui envoient des chunks au format « cache de blobs » ne sont pas encore gérés (le
  proxy désactive ce cache côté client, ce qui suffit en général).
- Le rendu CPU vise la lisibilité et la fidélité des formes, pas le rendu exact de Mojang (pas
  d'éclairage RTX, de particules ni de nuages pour l'instant).

## Format `.mcrec`

En-tête `MCREPLAY` + version + métadonnées JSON, puis un flux zstd d'enregistrements :
`delta µs (uvarint) | type (1 octet : 0 serveur→client, 1 client→serveur, 2 pack de ressources,
3 marqueur) | id du packet (uvarint) | longueur (uvarint) | payload`. Les packets sont gardés **bruts**,
exactement comme sur le réseau, y compris ceux que l'outil ne comprend pas encore. Un enregistrement
coupé net (crash, coupure) reste lisible jusqu'au dernier packet complet.

## Licence et crédits

- Protocole : gophertunnel (MIT). Serveur de test : Dragonfly (MIT). `internal/blocks/data/block_states.nbt`
  vient de Dragonfly (MIT).
- Les textures et modèles vanilla ne sont pas inclus : `mcreplay assets` les télécharge depuis
  [Mojang/bedrock-samples](https://github.com/Mojang/bedrock-samples) sur ta machine.
