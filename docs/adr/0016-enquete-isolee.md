# Une enquête par vie de conteneur, et une identité que l'agent ne peut pas choisir

Complète l'ADR 0015, qui laissait ouverte la façon de mener l'enquête. L'étape agent (`night-shift investigate agent`) lance Claude Code en lecture seule sur une demande d'enquête, écrit un résultat et s'arrête. La publication reste l'étape de confiance.

## Décisions

- **Deux fichiers, deux auteurs.** La **demande** (clés d'alerte, date, révision de la configuration, texte de l'alerte), au format des métadonnées de la publication, est écrite par le côté de confiance et montée en lecture seule chez l'agent, qui refuse de démarrer s'il peut l'écrire, elle ou un dossier de son chemin, liens suivis, ou s'en donner le droit (par ce chemin : un second montage du même dossier, inscriptible, n'est pas vu) : qui écrit un dossier remplace ce qu'il porte, et un propriétaire change les droits quand il veut, sauf sur un montage en lecture seule. Le **résultat** (état, raison d'échec, rapport) est écrit dans un volume à part. La publication prend l'identité de l'enquête dans la demande seulement ; le résultat n'est accepté que pour cette demande, lu sans suivre de lien symbolique et borné en taille.
- **Une attente bornée.** Un résultat absent, illisible ou d'une autre demande, passé `--wait`, est publié comme un échec.
- **Un marqueur avant le modèle.** L'agent écrit « en cours » avant tout appel. La vie suivante d'un conteneur qui trouve ce marqueur clôt la demande comme interrompue, sans rappeler le modèle : une panne en boucle ne vide pas le quota. Un marqueur illisible vaut « en cours ».
- **L'agent ne peut pas toucher au marqueur.** Il a le même utilisateur que l'étape qui le lance, et peut l'arrêter : par un signal, ou en épuisant la mémoire, le noyau choisissant alors le PID 1. Empêcher chaque arrêt demanderait une liste ; protéger le marqueur les couvre tous. Claude Code est donc lancé confiné par Landlock, sans privilège : aucune écriture sous le dossier du résultat (avant Linux 6.2, il peut encore vider le marqueur, ce qui clôt la demande), aucun accès à `/proc/1/fd` ni `/proc/1/mem`, donc ni aux journaux du conteneur ni à la mémoire du PID 1, et aucun signal au PID 1 à partir de Linux 6.12. Sans Landlock (Linux 5.13), l'agent ne démarre pas et le ticket le dit.
- **Une coupe ne précède jamais le contrôle des identifiants.** Ce que l'étape agent raccourcit garde un surplus de 16 384 caractères au plus, que la publication contrôle puis retire. Le début d'un long stderr, jeté au fil de l'eau, est noté comme une coupe, même si ce qui reste raccourcit ensuite. Le nettoyage et la coupe se font d'un même geste, sur le texte entier : une séquence d'échappement ouverte avant la coupe et fermée après elle cachait son contenu au contrôle, puis le publiait. Le texte exact du ticket ou du commentaire est contrôlé à son tour, comme il le sera avant l'envoi, et, dans un texte coupé ou nettoyé, 12 octets de suite d'un identifiant suffisent. Un identifiant trouvé à l'un ou à l'autre moment retient le rapport ; il ne supprime pas le ticket. Le label, envoyé à part, est contrôlé seul : mis bout à bout avec le corps, il complétait un identifiant que l'agent écrivait sans sa fin, et rien n'était publié. Seul un identifiant contenu en entier dans le label, ou dans ce que le ticket dit sans l'agent (phrases d'un rapport retenu comprises), empêche la publication : c'est une configuration à corriger.
- **Une enquête par vie du conteneur.** L'agent sort après son résultat et son superviseur le redémarre : racine en lecture seule, `tmpfs`, et un volume de résultat vidé avant chaque enquête, droits et attributs étendus compris. Il est le PID 1 et tue tout autre processus avant d'écrire le résultat. En attente (`--wait`), il vit au moins 11 secondes : en dessous de 10, Docker double le délai de redémarrage, jusqu'à une minute.
- **Les accès sont essayés par le code** avant le modèle. Une source muette est nommée par le code dans le résultat ; aucune source : échec, sans appel au modèle.
- **La frontière du cluster est le RBAC du compte fourni** (ADR 0003), la sortie est tenue par le proxy (ADR 0002) : l'API du cluster à son adresse exacte, avec son nom, et le seul `GET` du chemin de requête des métriques et des logs, que le proxy relaie lui-même.
- **Le harnais reste derrière un contrat** (ADR 0012) : l'enquête ne demande qu'un rapport et le déroulé de la conversation à un « enquêteur », dont Claude Code est le premier adaptateur.
- **La consigne est un fichier fourni par l'utilisateur.** La forme du rapport lui appartient ; le binaire ne l'impose pas. Sa révision est déclarée dans la demande, non vérifiée.

## Considered Options

- **Lancer un conteneur neuf par enquête**, par le `docker.sock`. Écarté : ce socket vaut la racine de l'hôte, et il faudrait le confier à une étape que les alertes pilotent.
- **Un agent permanent qui nettoie entre deux enquêtes.** Écarté : il faudrait énumérer ce qu'un agent hostile a pu laisser, processus compris. La sortie du conteneur le fait sans liste.
- **Faire porter les clés par le résultat**, ou écrire la demande dans le volume de l'agent. Écarté : un log piégé choisirait le ticket commenté. Un même utilisateur peut remplacer un fichier, ou le répertoire qui le porte.
- **Signer la demande.** Écarté : la publication la lit directement, une signature n'ajouterait qu'une clé à garder.
- **Rejouer une enquête interrompue.** Écarté : une enquête qui tue son conteneur serait relancée sans fin, aux frais du quota.
- **Reprendre HolmesGPT** (issue 141, première version). Écarté au profit du moteur des passes, avec son abonnement et sa doublure de test.
- **Un PID 1 qui ignore les signaux**, ou non « dumpable ». Écarté : ni l'un ni l'autre ne couvre le manque de mémoire, reproduit, après lequel la demande repartait sans fin.
- **Se passer de Landlock là où il manque.** Écarté : la garantie dépendrait de l'hôte sans que rien le dise.
- **Laisser le délai de redémarrage à Docker.** Écarté : mesuré de 0,1 s à 51 s pour des enquêtes brèves à la suite.
- **Un proxy HTTP qui filtre les tunnels vers les métriques.** Écarté : dans un tunnel, ni méthode ni chemin ne sont visibles.

## Consequences

- Un agent hostile choisit le texte de son rapport et peut saboter son enquête : au plus une enquête, dans ses plafonds, un redémarrage et un ticket, d'échec ou sans valeur. Il ne peut ni écrire le fichier du résultat (avant Linux 6.2, il peut le vider), ni changer l'identité de l'enquête, ni la faire rejouer.
- Le marqueur n'est pas forcé sur le disque : une coupure de courant de l'hôte dans les secondes qui suivent peut le perdre, et l'enquête repartirait une fois.
- Landlock ne couvre ni les droits ni les attributs étendus : l'étape agent les remet avant de lire et d'écrire. Il ne couvre pas non plus `prlimit` sur le PID 1 : au plus un redémarrage, demande close.
- Une demande sous un dossier que l'agent écrit (`/tmp`, HOME) est refusée, même montée en lecture seule. Une demande dont l'agent est propriétaire l'est aussi, sauf sur un montage en lecture seule.
- Dans un texte coupé ou nettoyé, 12 octets communs retiennent un rapport à tort : préfixe connu d'un jeton, début de tout JWT, adresse d'une URL à mot de passe, nom de compte repris dans un mot de passe. Une couleur ou une seule commande de plus de 300 caractères y suffit.
- Le modèle lit les identifiants qu'on lui donne ; la publication retient un rapport qui en porte un, dans les limites de l'ADR 0015.
- Qui écrit les demandes (le futur déclencheur) les écrit d'un seul geste, et une à la fois : le volume ne porte qu'un résultat.
- Les passes ne changent pas.
