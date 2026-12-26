// Package confine lance un programme qui ne peut ni écrire dans un dossier
// protégé, ni atteindre les processus qui ne descendent pas de lui, alors
// qu'il a le même utilisateur que son lanceur. Il s'appuie sur Landlock, que
// Linux offre sans privilège à partir de sa version 5.13 (ADR 0016).
//
// Landlock ne couvre pas chmod, chown ni les attributs étendus : le programme
// confiné peut encore changer les droits du dossier protégé, dont il est
// propriétaire, mais ni le vider, ni changer ce qu'il contient.
package confine

import "errors"

// ErrUnavailable dit que le système n'offre pas Landlock.
var ErrUnavailable = errors.New("confinement impossible, Landlock est absent de ce noyau (Linux 5.13 ou plus, module landlock actif)")
