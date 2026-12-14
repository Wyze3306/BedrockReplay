# Idées de shorts à tourner avec mcreplay

Le principe : tu joues normalement à travers `mcreplay record`, et c'est **après coup** que tu
choisis les angles, les ralentis et le montage. Tu n'as donc pas besoin de « jouer pour la
caméra » : enregistre tout, garde ce qui marche.

```sh
mcreplay record -server play.ton-serveur.fr -o session.mcrec    # tu joues
mcreplay shorts session.mcrec -analyze                           # ce qu'il a trouvé
mcreplay shorts session.mcrec -o short.mp4                       # montage automatique
```

Une session de 20 minutes peut contenir plusieurs shorts : coupe-la avec `-from`/`-to` dans
`mcreplay render`, ou pose des marqueurs pendant que tu joues (voir le README).

## Ce qui marche dans un short (et pourquoi le monteur le fait)

1. **Les 2 premières secondes décident de tout.** L'accroche doit poser une tension qu'on veut voir
   résolue : « 1 CONTRE 3 », « POV : … », « il lui restait 1 cœur ». Le monteur l'affiche en gros
   dès la première image, sur un plan qui la montre (le héros seul face aux autres).
2. **Pas de temps mort.** Les passages sans coups sont accélérés (×1,7), les kills ralentis (×0,3).
3. **Une boucle de récompense régulière** : compteur 1/3, 2/3, ACE, flash, son de « ding » qui
   monte d'un demi-ton à chaque kill.
4. **Le son compte autant que l'image** : impacts synchronisés, beat calé sur le premier kill.
5. **Finir sur une question** (« TU AURAIS SURVÉCU ? ») : les commentaires font remonter la vidéo.
6. **Court** : entre 15 et 35 secondes. Une vidéo regardée jusqu'au bout et revue vaut plus
   qu'une longue vidéo abandonnée.

## 20 idées

### PvP (template `fight`)
| idée | accroche (`-hook`) | question finale (`-outro`) |
|------|--------------------|----------------------------|
| 1 contre plusieurs | `1 CONTRE 3` | `TU AURAIS\nSURVÉCU ?` |
| Gagner à un cœur | `IL LUI RESTAIT\n1 CŒUR` | `CHANCE OU\nSKILL ?` |
| Le retournement | `IL ÉTAIT\nMORT...` | `TU AURAIS\nABANDONNÉ ?` |
| Débutant contre pro | `NIVEAU 1\nVS NIVEAU 100` | `T'ES LEQUEL\nDES DEUX ?` |
| Armure en cuir contre netherite | `CUIR VS\nNETHERITE` | `C'EST POSSIBLE ?` |
| Le duel du siècle | `LE DUEL\nLE PLUS SERRÉ` | `T'AURAIS PARIÉ\nSUR QUI ?` |
| La vengeance | `IL M'A TUÉ\nIL Y A 5 MIN` | `MÉRITÉ ?` |
| Kill en un combo | `0 DÉGÂT\nREÇU` | `QUI FAIT MIEUX ?` |

Astuce : `-subject NomDuJoueur` suit un autre joueur que toi (le gagnant d'un duel, par exemple).

### Pièges et explosions (template `explosion`)
| idée | accroche | question finale |
|------|----------|-----------------|
| Maison piégée | `POV : TON POTE\nT'INVITE CHEZ LUI` | `IL A RIEN\nVU VENIR` |
| Le faux coffre | `NE JAMAIS OUVRIR\nCE COFFRE` | `TU L'AURAIS\nOUVERT ?` |
| Le cadeau | `JE LUI AI FAIT\nUN CADEAU` | `ON EST ENCORE\nAMIS ?` |
| Base raidée | `3 HEURES\nDE TRAVAIL...` | `ÇA FAIT MAL ?` |

### Construction (template `build`)
| idée | accroche | question finale |
|------|----------|-----------------|
| Timelapse d'un build | `UN CHÂTEAU\nEN 20 SECONDES` | `TU METTRAIS\nCOMBIEN /10 ?` |
| Build battle | `30 SECONDES\nPOUR CONSTRUIRE` | `QUI A GAGNÉ ?` |
| Avant / après | `MA BASE\nAVANT / APRÈS` | `TU PRÉFÈRES\nLAQUELLE ?` |
| Le défi impossible | `UNE MAISON\nAVEC 64 BLOCS` | `TU PEUX\nFAIRE MIEUX ?` |

### Formats à séries (pour fidéliser)
- **« Jour 1, jour 2… »** : une série de clips de la même session, avec le même style de titre.
- **« Note mon kill de 1 à 10 »** : un seul kill par vidéo, très court, avec une question.
- **« Le pire joueur du serveur »** : les fails, ralentis et accompagnés de bruitages.
- **« J'ai rejoué ce combat sous tous les angles »** : avec `mcreplay serve` et une vraie
  caméra en jeu (shaders), pour un rendu plus beau que le rendu CPU.

## Bonnes pratiques

- **Règlement du serveur** : demande avant de publier des vidéos où on voit d'autres joueurs, et
  vérifie que le proxy est autorisé. Floute ou masque les pseudos si besoin (`-no-names` dans
  `render`).
- **Honnêteté** : ne présente pas une scène jouée en local comme si elle venait d'un vrai serveur.
  Les vidéos du dossier d'exemple ont été tournées en local avec des bots.
- **Musique** : le beat est généré par le programme et libre de droits. Si tu remplaces le son par une
  musique tendance (souvent plus efficace sur TikTok), ajoute-la depuis l'application elle-même
  pour rester dans les règles de droits d'auteur.
