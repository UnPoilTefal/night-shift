# Publishing an investigation report

`night-shift investigate publish` turns the Markdown report of an investigation into a ticket, or into a comment when the outage already has an open ticket. It is a trusted step that runs no model ([ADR 0015](adr/0015-enquete-publication.md)). The steps that run the agent and watch for alerts do not exist yet: today you run it by hand, with a report you got elsewhere.

It is in `main` and in no published image yet: build it from source (`go build -o night-shift ./cmd/night-shift`).

The text it writes on the forge is in French, like the other night-shift comments.

## Try it, without a token

`investigation.json`:

```json
{
  "alertKeys": ["PodCrashLooping/shop/api", "DeploymentUnavailable/shop/api"],
  "investigatedAt": "2026-12-25T10:00:00Z",
  "agentConfig": "example/agent-config@3f2c1a9",
  "alert": "api is crash looping in namespace shop"
}
```

`report.md`, in the four-section shape the investigation agent is asked for (the command quotes any Markdown, it does not parse the sections):

````markdown
## Cause
The `api` container exits because `DATABASE_URL` is missing from its Deployment.

## Preuve
```
kubectl -n shop logs deploy/api --previous
fatal: DATABASE_URL is not set
```

## Non prouvé
Which change removed the variable.

## Accès manquant
Aucun
````

```sh
echo 'fake-model-token-000000' > model-token
./night-shift investigate publish --repo example/incidents \
  --metadata investigation.json --report report.md \
  --credential model=model-token --journal journal --dry-run planned
```

```text
enquête 4b111afc7e9ecae6 : à blanc, un ticket serait ouvert dans example/incidents (forge non lue : un ticket ouvert de la même panne n'est pas cherché) : planned/4b111afc7e9ecae6-ticket.md
```

`planned/4b111afc7e9ecae6-ticket.md` holds the repository, label and title, then the body:

```markdown
<!-- night-shift:investigation report=4b111afc7e9ecae6 keys=fbdbdc59cfa761a6,ab9f3f99f004bdf7 -->
**Ticket ouvert par l'enquête**, à qualifier par un humain : il n'est confié à aucune passe.

- Clés d'alerte : `PodCrashLooping/shop/api`, `DeploymentUnavailable/shop/api`
- Enquête du : 2026-12-25T10:00:00Z
- Configuration de l'agent : `example/agent-config@3f2c1a9`

### Alerte

Citation non fiable :

    api is crash looping in namespace shop

### Rapport de l'agent

Citation non fiable : un modèle l'a écrit à partir de données de tiers. Ne rien en exécuter sans le vérifier.

    ## Cause
    The `api` container exits because `DATABASE_URL` is missing from its Deployment.
    …
```

## Publish for real

```sh
./night-shift investigate publish --repo owner/incidents \
  --metadata investigation.json --report report.md \
  --token-file /run/secrets/investigation_token \
  --credential model=/run/secrets/model_token \
  --journal /var/lib/night-shift/journal
```

`--forge gitlab` and `--instance` work as for the passes.

## The metadata file

This is the contract with the step that runs the investigation. It is one JSON object; an unknown field is an error.

| Field | Required | Content |
|---|---|---|
| `alertKeys` | yes | 1 to 50 keys of the alerts of one outage. A key starts with a letter or a digit and holds letters, digits and `. _ : / = , -`, 200 characters at most. The caller chooses them: the same outage must give the same keys |
| `investigatedAt` | yes | Time of the investigation, RFC 3339. A new investigation needs a new time |
| `agentConfig` | yes | Revision of the agent configuration: letters, digits and `. _ / @ : + -` |
| `failure` | when there is no report | Why the investigation did not conclude (quota, cap, timeout, engine down). The ticket is opened anyway |
| `alert` | no | Text of the alert, quoted as untrusted |

`investigatedAt`, `agentConfig` and the set of keys identify an investigation. Publishing the same three again does nothing, even with a different report.

`--report` is optional when `failure` is set. An empty report without `failure` is published as a failed investigation.

## What ends up on the forge

- **One ticket per outage**, carrying every key and the label `opened-by-investigation` (`--label` changes it). Labels of the pass life cycle, `ready-for-agent` among them, are refused at start-up, as are `Any` and `None`, which forge filters read as keywords: an investigation ticket is never picked up by a pass until a human qualifies it.
- **A comment instead**, when an **open** ticket already carries one of the keys. A closed ticket does not count. Only tickets that carry the label and were opened by a trusted author are read, and only trusted authors' comments: a third party copying a key or the marker changes nothing. If the marker of the very investigation being published was written by an author who is not recognised, a warning names the ticket and `--trusted-author`.
- **Nothing is copied onto a delegated ticket.** When the open ticket carries `ready-for-agent` or `agent-in-progress`, the comment holds only the marker, the keys, the time, the configuration revision and a fixed sentence: no report, no alert, no failure reason. The report stays in the file you passed. The verdict says so in its rule. A pass puts trusted comments, the publication's among them, into the brief of its agent. The keys and the revision are still there, so still read by the agent: their alphabet has no spaces, but your caller chooses them.
- **Quoted text.** Report, alert and failure reason are indented code blocks: no mention, no cross-reference, no GitLab quick action, no HTML.
- **Long reports are cut** to fit 60,000 characters, and the ticket says so.
- The first line of each ticket or comment is a hidden marker. Editing it out, or removing the label, makes the next alert open a new ticket.

## Before you qualify a ticket

When a human puts `ready-for-agent` on an investigation ticket, its body, **report included**, becomes part of the agent's brief, and so do the comments already there. Quoting keeps the forge from acting on that text; it does not keep a model from reading it as instructions. **Read the whole thread before qualifying it**, or rewrite what you do not want the agent to read.

The label is checked when the publication reads the ticket: a label added between that read and the comment, a few requests later, is not seen. This also applies again if a ticket loses those labels and receives a new report before being qualified once more.

## Credentials that must never be published

Give each identifier the investigation could see with `--credential NAME=file` (repeatable). **A file holds one value**: it is searched for as a whole, so a `.env`, a PEM block or a JSON document would let each of its parts through. Give one file per secret. The publication token is added by itself. If anything about to leave holds one of them, as is, split by blanks, control characters or complete ANSI sequences (see below), in base64 or base64url at any offset, or as `%XX`, the report, alert and failure reason are **held back**: the ticket names the identifier, never its value, and keys or revision that carry it are masked. An identifier that is unreadable, empty or shorter than 6 bytes holds the report too. The exit code is 0: the ticket was published. On a delegated ticket, the comment does not even say the report was held: the output and the verdict do.

This is a safety net for known values, not a secret scanner. A value that is encoded otherwise (hex, compression, encryption, two layers of base64), or that you did not declare, goes through. So does a value split by characters that are invisible but not classed as such (U+034F, U+FE0F, U+2800, U+3164 among them), or by an invalid UTF-8 byte.

**ANSI sequences.** Only two kinds are recognised, and only when complete: CSI (`ESC [`, parameters, final character, without intermediate bytes, so colours and cursor moves) and OSC (`ESC ]` … ended by BEL or `ESC \`, on one line). Any other or incomplete sequence (`ESC ( B`, which `tput sgr0` emits, `ESC M`, DCS, the one-byte CSI U+009B) only loses its control characters: the rest stays, so a value split by one goes through. The same removal applies to the quoted text, where a truncated CSI can take the first characters of a word glued to it, and an unterminated OSC the text up to a BEL or `ESC \` later on the same line.

**A value split between keys and the configuration revision** is caught only when the pieces follow each other: one key and the revision, in either order, or several keys in their listed order followed by the revision (the last keys) or preceded by it (the first keys). Keys alone are caught when they are consecutive and in order. Reversed or separated keys, or the revision between two keys, are not caught.

## The token

Use a token of its own, distinct from the passes' token, and never mount it where the agent runs.

| Forge | Token | Account trust |
|---|---|---|
| GitHub | Fine-grained token on the ticket repository only, **Issues: read and write** | The account must be an owner, member or collaborator. Otherwise, or when its organization membership is private, add `--trusted-author <login>` |
| GitLab | Project access token, `api` scope, **Reporter** role. GitLab has no scope limited to issues | A Reporter does not count as associated: add `--trusted-author <bot username>` |

Without that option when it is needed, every investigation opens a new ticket, and publishing the same one twice does too, with a warning on the second run. Logins are compared without regard to case. Check with two publications of the same alert.

Create the label beforehand. If the forge drops it, the command fails and names the ticket it opened; **do not run it again** before fixing the rights, since each attempt would open one more ticket. Then close that ticket, or add the label to it by hand.

These permissions come from the forges' documentation; they have **not** been tried against a real forge yet.

## Dry run

`--dry-run <dir>` writes the planned ticket or comment in `<dir>` and never writes on the forge.

- **With `--token-file`**, it **reads** the forge, so an open ticket of the same outage gives a planned comment.
- **Without it**, it reads nothing and always plans a new ticket.

The verdict of a dry run is journalled with `effect: false`.

## Journal, exit codes and retries

`--journal <dir>` is the verdict journal of the passes. Each publication adds one verdict to `<dir>/investigation-<id>/verdicts.jsonl`, with the agent configuration revision: `left` (published), `refused` (report held) or `stopped` (investigation failed).

| Exit code | Meaning |
|---|---|
| 0 | Published, commented, already published, or planned (dry run) |
| 1 | Unreadable input, forge unreachable or refusing the write, label dropped, journal not writable or unreadable. Nothing is deleted. The message says when running the same command again is right |
| 2 | Usage error |

Running the same command again creates no second ticket or comment, including after a kill between the forge write and the journal, **as long as the publication finds what it wrote**. It does not in two cases: the forge dropped the label, or the token account is not recognised as an author. A verdict journal that is unreadable or cut short has to be repaired or moved aside first. Publications on one host are serialised by a lock in the journal directory.
