# Une enquête n'est pas une passe ; la publication reste sa seule voie d'écriture sur la forge

Complète l'ADR 0008. Celui-ci dit qu'un déclencheur demande toujours une passe. Une **enquête** sur une alerte (voir le glossaire) n'en est pas une : elle ne réserve aucun ticket prêt, ne touche aucun code et n'a pas de digest. Son déclencheur demandera une enquête, et les passes ne changent pas.

L'enquête suit la même séparation que la passe (ADR 0002, 0005) : un agent sans aucun droit sur la forge rend un rapport, et une étape de confiance, sans modèle, le **publie** (`night-shift investigate publish`). Elle ouvre un ticket, ou commente le ticket ouvert de la même panne, et ne fait rien d'autre. Elle est la seule à détenir un jeton, qui lui est propre, limité aux tickets d'un dépôt et lu dans un fichier.

## Décisions

- **Le ticket n'est jamais éligible à une passe.** La publication ne pose que son label, et refuse au lancement un label du cycle de vie des passes. Un humain qualifie le ticket avant toute délégation.
- **Tout ce que l'enquête a écrit est non fiable**, rapport, texte de l'alerte et raison d'échec compris : cité en bloc de code indenté, où aucune forge n'interprète de mention, de référence, d'action rapide ni de HTML. Les clés d'alerte et la révision de la configuration, écrites hors citation, ont un alphabet fermé.
- **Un rapport qui porte un identifiant de l'exécution est retenu**, comme celui qu'on ne peut pas contrôler. Le ticket le dit et nomme l'identifiant.
- **La forge est la seule mémoire.** La marque d'un ticket ou d'un commentaire (empreintes de l'enquête et des clés) dit ce qui est publié : une relance ou une interruption ne publie rien deux fois, sans état local à préserver. La marque ne compte que si le ticket porte le label et que son auteur, ou celui du commentaire, est de confiance.
- **La recherche et la création sont deux méthodes de la source de tickets** (ADR 0012) : lister les tickets d'un label, et ouvrir un ticket avec son label en une seule opération. La recherche sert aussi au futur déclencheur, avant d'enquêter.

## Considered Options

- **Faire ouvrir le ticket par l'agent**, avec un jeton limité aux issues. Écarté, comme à l'ADR 0005 : un log piégé atteindrait le jeton.
- **Faire d'une alerte une passe.** Écarté : il n'y a ni file, ni réservation, ni change à relire, et la sérialisation des passes retarderait le diagnostic.
- **Garder l'état de la publication dans un fichier local.** Écarté : perdu avec le volume, et faux dès que l'étape meurt entre la forge et le disque.
- **Retrouver le ticket par la recherche plein texte de la forge.** Écarté : indexée avec retard, différente d'une forge à l'autre, et ouverte à quiconque recopie une clé.
- **Créer le ticket puis poser le label.** Écarté : une interruption entre les deux laisse un ticket que la relance ne retrouve pas.

## Consequences

- Un ticket d'enquête dont on retire le label, ou la ligne de marque, n'est plus reconnu : la même panne en ouvre un autre.
- La lecture des tickets fermés se borne à ceux mis à jour depuis la veille de l'enquête, assez pour reconnaître une enquête déjà publiée.
- Deux publications simultanées sont sérialisées par un verrou sur le journal, donc sur une seule machine. Deux machines qui publieraient la même panne au même instant ouvriraient deux tickets.
- L'auteur de confiance est celui que la forge dit associé au dépôt. Quand elle ne le dit pas du compte du jeton, `--trusted-author` le nomme ; sans lui, chaque enquête ouvrirait un ticket.
