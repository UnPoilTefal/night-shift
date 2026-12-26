# Investigations

An **investigation** turns an alert into a ticket in two isolated steps ([ADR 0015](adr/0015-enquete-publication.md), [ADR 0016](adr/0016-enquete-isolee.md)):

| Step | Command | Trusted | Runs a model | Forge token |
|---|---|---|---|---|
| Investigate | `night-shift investigate agent` | No | Yes, Claude Code | Never |
| Publish | `night-shift investigate publish` | Yes | No | Yes, its own |

Nothing watches for alerts yet: you write the request yourself ([#141](https://github.com/UnPoilTefal/night-shift/issues/141)).

Both steps are in `main`. The investigation image, `night-shift-investigate`, is in **no published version**: build it from source (`make images`, tag `dev`).

The text written on the forge is in French, like the other night-shift comments.

## Run an investigation

[`examples/investigate/`](../examples/investigate/) is a Docker Compose stack with three services: `agent`, its egress `proxy`, and `publish`, a dry run by default. It needs Docker Engine 28 or later, on a kernel with [Landlock](https://docs.kernel.org/userspace-api/landlock.html) (Linux 5.13 or later, `landlock` module active); without it, the agent does not start and the ticket says so.

1. **Declare the destinations** in `egress.conf`: the metrics backend (Prometheus API), the logs backend (VictoriaLogs) and the cluster API, with its exact IP address and port.
2. **Create a read-only account** on the cluster with [`rbac.yaml`](../examples/investigate/rbac.yaml).
3. **Write one file per credential** in `secrets/`, readable by UID 65532: `model_token`, `kube_token`, `kube_ca`, `metrics_password`, `logs_password`. Leave a file empty for a source you do not use, and remove its `--credential` line from the `publish` service: an empty credential holds every report back.
4. **Set the cluster address** in `.env`: `NIGHT_SHIFT_KUBE_SERVER=https://192.0.2.10:6443`. The other settings are listed at the top of `compose.yaml`.
5. **Write your instructions** in `instructions.md` (a generic set is provided).
6. Start the stack, drop a request, publish:

```sh
make images                                  # from the repository root
cd examples/investigate
docker compose up --detach
cp request.example.json request/.next && mv request/.next request/request.json
docker compose run --rm publish              # waits for the result, then plans the ticket
```

The planned ticket is in the `publication` volume, under the path the command prints.

### The request and the result

| File | Written by | The agent can |
|---|---|---|
| `request.json` | you, the trusted side | read it only (read-only mount) |
| `result.json` | the agent step, from what Claude Code returns, in its own volume | choose the report in it, not write the file: it is **untrusted** |

The request is [the metadata file](#the-metadata-file) of the publication, without `failure`. `publish --metadata request.json --result result.json` takes the alert keys, the time and the configuration revision **from the request only**. The result gives a report or a failure reason, and is accepted only for that very request. An agent that rewrites everything it can write still cannot choose which ticket gets its text.

The agent step refuses to start if it can write the request or any folder on its path, or could give itself that right: whoever can write a folder can replace what it holds, and the owner of a file can always make it writable. The folders a symbolic link goes through count too. Being the owner is accepted on a read-only mount only. So a request under `/tmp` or `HOME` is refused, **even as a read-only mount**: mount its folder read-only elsewhere, `/request` in the example.

It checks the path you give it, not the other mounts. **Mount the request once**: if the same folder is also mounted writable somewhere else in the container, the agent can rewrite the request there and choose the identity. Nothing protects against that.

`--wait` (10 minutes by default) bounds the wait. A result that is still missing, unreadable, or for another request is **published as a failed investigation**: no silent error, no endless wait.

`agentConfig` is **declared, not verified**: put there the revision of your instructions.

Write the request in one step (`mv`, as above). The same keys, time and revision are the same investigation: it is not run twice.

### One investigation per container life

With `--wait`, the agent waits for a new request, investigates, writes the result and exits; Docker restarts it on a clean container (read-only root, `tmpfs`, emptied result volume). Before writing the result, it kills every other process of the container, detached ones included, so it must run as PID 1 (`init: false`) and refuses to start otherwise. It also stays up at least 11 seconds: below 10, Docker doubles the restart delay, up to one minute.

If the agent or the container dies mid-way, the next life closes the request as *interrupted* and does **not** call the model again. To retry, write a request with a new time.

This holds against a hostile agent too. A `running` marker is written to the result volume before the model is called, and Claude Code and all its commands run confined by Landlock: they cannot write, replace or delete anything under `--result`. One exception: before Linux 6.2, Landlock does not cover `truncate`, so they can empty the marker. However the container dies, the marker is still there. They can still take permissions away from the volume; the next life restores them, and a marker it cannot read, an empty one included, closes the request as well. What an agent can do to its own container:

| Way | Effect | Investigations run |
|---|---|---|
| Signal PID 1, Linux 6.12 or later | Refused by Landlock | 1 |
| Signal PID 1, older kernel | One restart, request closed. `TERM` is read as a container stop | 1 |
| Exhaust the memory, so that the kernel kills PID 1 | One restart, request closed | 1 |
| Lower the limits of PID 1 with `prlimit` (open files, memory…), which Landlock does not cover | One restart at most, request closed | 1 |
| Exhaust the processes | Stopped at `--timeout`; if PID 1 dies of it, one restart, request closed | 1 |
| Read or write PID 1 through `/proc/1/fd` or `/proc/1/mem` | Refused by Landlock | 1 |

The marker is not forced to disk: a host that loses power within seconds of the start could lose it, and the request would run once more. The agent cannot cause that.

### Caps and failures

| Cap | Option | Default |
|---|---|---|
| Duration | `--timeout` | 5 minutes |
| Model steps | `--max-turns` | 25 |

A timeout, an exhausted step budget, a quota (429), an overloaded model (529), a killed or silent agent: each gives a ticket that says why. The report ends with the duration, the steps and cost announced by Claude Code, the commands run and the permission refusals.

Before calling the model, the agent step tries each configured source. A refused or unreachable source is **named in the result by the code**, not by the model, and the investigation goes on with the others. If none answers, a failure is published and the model is not called. The cluster check is `kubectl auth whoami`: it tells that the identity is accepted, not what it may read.

### Sources

| Source | The agent runs | Settings of the `agent` service |
|---|---|---|
| Cluster | `kubectl` | `NIGHT_SHIFT_KUBE_SERVER`, `NIGHT_SHIFT_KUBE_TOKEN_FILE`, `NIGHT_SHIFT_KUBE_CA_FILE` (empty: system authorities) |
| Metrics | `metrics '<PromQL>' [lines]`, one line per sample | `NIGHT_SHIFT_METRICS_URL`, `_USER`, `_PASSWORD_FILE` or `_TOKEN_FILE` |
| Logs | `logs '<LogsQL>' [period] [lines]` | `NIGHT_SHIFT_LOGS_URL`, same suffixes |

Model authentication is a subscription token (`CLAUDE_CODE_OAUTH_TOKEN_FILE`, `--auth subscription`) or an API key (`ANTHROPIC_API_KEY_FILE`, `--auth api-key`), as for the passes.

## What holds the agent, and what does not

- **The RBAC of the account you give it is the boundary on the cluster**, not the list of commands Claude Code is allowed to run. Give `get`, `list` and `watch`, with no `secrets`, no `exec`, no `port-forward` and no `proxy`.
- **The proxy** is its only way out. It admits the model API, the cluster API at its exact address, and `GET` on the query path of the metrics and logs backends. It does not limit what a query reads.
- **It holds no forge token** and refuses to start with one.
- **The model can read the credentials it is given** (model, cluster, metrics, logs). The publication holds a report that carries one, within [the limits below](#credentials-that-must-never-be-published). Make them read-only and short-lived.
- **The report is untrusted.** The agent chooses what it says, and can sabotage its own investigation ([how](#one-investigation-per-container-life)), which gives a published failure or a report without value, never a missing ticket (one configuration error apart, [below](#credentials-that-must-never-be-published)). It cannot write the result file itself (before Linux 6.2, it can empty it), nor change the identity of the investigation.
- **Container logs** carry the investigation identifier, its state, the unreachable sources and configuration errors: never the report. The agent's processes cannot write to them: Landlock closes `/proc/1/fd` to them. Do not give the container a terminal (`tty: true`): its device would be another way in.
- **Landlock does not cover** permissions and extended attributes, which the agent can change on the result volume. The agent step resets them before each write, and says on stderr when an attribute or ACL stays.

# Publishing a report

`night-shift investigate publish` turns the Markdown report of an investigation into a ticket, or into a comment when the outage already has an open ticket. It can also publish a report you got elsewhere (`--report`), as below.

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

With the Compose example, give the `publish` service a network and its token in a `compose.override.yaml`, and replace `--dry-run /publication/planned` by `--token-file`:

```yaml
services:
  publish:
    network_mode: bridge
    command: ["night-shift", "investigate", "publish", "--repo", "owner/incidents",
              "--metadata", "/request/request.json", "--result", "/out/result.json",
              "--journal", "/publication/journal",
              "--token-file", "/run/secrets/forge_token",
              "--credential", "modele=/run/secrets/model_token",
              "--credential", "cluster=/run/secrets/kube_token",
              "--credential", "metriques=/run/secrets/metrics_password",
              "--credential", "logs=/run/secrets/logs_password"]
    secrets: [forge_token]
secrets:
  forge_token:
    file: ./secrets/forge_token
```

## The metadata file

This is the contract with the step that runs the investigation, which calls it the request. It is one JSON object; an unknown field is an error.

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

Give each identifier the investigation could see with `--credential NAME=file` (repeatable). **A file holds one value**: it is searched for as a whole, so a `.env`, a PEM block or a JSON document would let each of its parts through. Give one file per secret. The publication token is added by itself. If anything about to leave holds one of them, as is, split by blanks, control characters or complete ANSI sequences (see below), in base64 or base64url at any offset, or as `%XX`, the report, alert and failure reason are **held back**: the ticket names the identifier, never its value, and keys or revision that carry it are masked. The check runs twice: on what the agent step returned, with what is about to be cut, then on the exact text of the ticket or comment. An identifier that is unreadable, empty or shorter than 6 bytes holds the report too. The exit code is 0: the ticket was published. One case publishes nothing, with exit code 1: the value of a credential is **entirely** in the label, or in what the ticket says without the agent, the sentences of a held report included (a password that is a word of those sentences, for instance). Change that label or that credential. The label is checked on its own: what the agent writes cannot complete it. On a delegated ticket, the comment does not even say the report was held: the output and the verdict do.

This is a safety net for known values, not a secret scanner. A value that is encoded otherwise (hex, compression, encryption, two layers of base64), or that you did not declare, goes through. So does a part of a value: if the agent, or the tool it uses, cuts its output in the middle of a credential, only that part reaches the report. night-shift's own cuts do not let one out: `metrics` and `logs` cut long lines between two words, and what the agent step shortens (commands at 300 characters, report at 36,000, failure details at 4,000, stderr at its last 2,000) goes to the publication with up to 16,384 more characters, checked and then dropped. The start of a long stderr is dropped earlier, and noted: what remains counts as cut. And in a text that the publication shortens or cleans, **12 consecutive bytes** of a credential are enough to hold the report; a shorter part can remain. Also not caught is a value split by characters that are invisible but not classed as such (U+034F, U+FE0F, U+2800, U+3164 among them), or by an invalid UTF-8 byte.

**Reports held by mistake.** Those 12 bytes can be anywhere in the value, its start, middle or end, and a harmless text can hold them:

- the known prefix of a token (`sk-ant-oat01-`, `sk-ant-api03-`);
- the start of **any** JWT, when a declared credential is one, such as a service account token: they all start alike;
- the address of a server, when the declared value is a URL with a password in it;
- an account name, when the password contains it.

This applies only to a text that the publication shortens or cleans, but it takes little: a colour, a long report, or **a single command longer than 300 characters**, since the commands are part of the report. An unchanged text is held only for a whole value. Declare the password alone rather than the URL, and use random values.

**ANSI sequences.** Only two kinds are recognised, and only when complete: CSI (`ESC [`, parameters, final character, without intermediate bytes, so colours and cursor moves) and OSC (`ESC ]` … ended by BEL or `ESC \`, on one line). Any other or incomplete sequence (`ESC ( B`, which `tput sgr0` emits, `ESC M`, DCS, the one-byte CSI U+009B) only loses its control characters: the rest stays, so a value split by one is caught only if 12 consecutive bytes of it remain. A sequence that a cut goes through is removed whole. The same removal applies to the quoted text, where a truncated CSI can take the first characters of a word glued to it, and an unterminated OSC the text up to a BEL or `ESC \` later on the same line.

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
