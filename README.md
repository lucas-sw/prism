<div align="center">

<img src="docs/logo.png" width="88" height="88" alt="Prism">

# Prism

**Declarative binary protocol for Go: one `.proto` + TOML contract, generated client and server glue, wired as a directory-as-service project.**

[![CI](https://github.com/lucas-sw/prism/actions/workflows/ci.yml/badge.svg)](https://github.com/lucas-sw/prism/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/lucas-sw/prism)](https://github.com/lucas-sw/prism/blob/main/go.mod)
[![License](https://img.shields.io/github/license/lucas-sw/prism)](LICENSE)

[English](README.md) · [简体中文](README.zh-CN.md) · [Documentation](docs/ARCHITECTURE.md)

</div>

---

## What Prism Is / Is Not

**Is:** frame codec and command routing, request/reply pairing with per-command
sequence fields, client dial/reconnect and server listen/identity binding,
protocol glue generation, project scaffolding, and statically-enforced
dependency boundaries between services (`prism check`).

**Is not:** service discovery, message queues, business orchestration,
workflow engines, or a generic protocol gateway. Those belong to your code or
to dedicated infrastructure.

## Quick Start

> **On an intranet? Start with [docs/USAGE.md](docs/USAGE.md)** — a
> verified zero-to-running walkthrough (module proxy, `replace`, `group`
> whitelist, and the other things that bite behind a firewall).

```bash
# 1. Get the source and build the tools (recommended on an intranet: no module proxy needed)
git clone ssh://git@10.15.17.52:2222/dcpc/prism.git && cd prism
make cli && make plugin
export PATH="$PWD/.bin:$PATH"
prism doctor                     # verify the toolchain
prism doc web                    # ★ read all docs at http://127.0.0.1:8099
# Docs are embedded in the binary and work offline. Details: docs/USAGE.md, docs/INSTALL.md
```

### Note: installing with `go install` (GitLab source)

The module path is **`github.com/lucas-sw/prism`**, but the repository is hosted on GitLab.
`go install` requires both to match, so a direct install fails:

```
go: github.com/lucas-sw/prism/cmd/prism@main: unrecognized import path
```

Use git's `insteadOf` to rewrite the module path to GitLab. **One-time setup**:

```bash
# ① mark as private (skip proxy and sumdb verification)
go env -w GOPRIVATE=github.com/lucas-sw/prism
go env -w GONOSUMDB=github.com/lucas-sw/prism

# ② tell git where this module path actually lives
git config --global url."ssh://git@10.15.17.52:2222/dcpc/prism".insteadOf \
    "https://github.com/lucas-sw/prism"
```

Then install:

```bash
go install github.com/lucas-sw/prism/cmd/prism@v0.0.1
go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@v0.0.1

prism version
prism doc web          # open http://127.0.0.1:8099
```

> Tag `v0.0.1` is published — use `@latest` for the newest release, or `@<commit>` to pin.

When generating a new project from an installed binary, `go.mod` has no prism version
(the repo has no tag, so it cannot be hardcoded). `prism init` will then suggest:

```bash
go get github.com/lucas-sw/prism@latest
```

It does not suggest that when `prism proxy` already pointed at a local source and a
`replace` was written into `go.mod`.

**To undo** (e.g. when pulling this repo from the real GitHub again):

```bash
git config --global --unset url."ssh://git@10.15.17.52:2222/dcpc/prism".insteadOf
go env -u GOPRIVATE GONOSUMDB
```

> **Note**: `insteadOf` is global — after configuring it, *every* git operation on this
> machine touching `github.com/lucas-sw/prism` goes to GitLab.

```bash
# 2. Generate a project, one service, then build and run
prism init demo -m example.com/demo
prism add echo --role=server --addr=127.0.0.1:19400
prism gen
prism check
go run .
```

The only files you edit are the contract and the controller:

```toml
# apps/echo/proto/echo.toml — compile-time contract
[prism]
roles   = ["server"]
framing = "cmd16"
name    = "echo"

[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x10
req_msg   = "EchoReq"
resp_cmd  = 0x90
resp_msg  = "EchoAns"
```

```go
// apps/echo/controller/controller.go — business, ~4 lines
func (c *Controller) EchoReq(ctx *interaction.Context, req *echopb.EchoReq) (*echopb.EchoAns, error) {
	return &echopb.EchoAns{Payload: req.GetPayload(), Length: uint32(len(req.GetPayload()))}, nil
}
```

Runtime configuration (ports, reconnect, cache, log level) lives in `prism.toml`
at the project root — generated code never hardcodes it.

## Built-in Documentation Server

```bash
prism doc web
```

```
prism doc server started

  open   http://127.0.0.1:8099
  stop   Ctrl+C
```

Open it in a browser to read every document — usage guide, CLI reference,
engineering paradigm, verification and release process.

- **Docs are embedded in the `prism` binary** — no source tree needed, works offline
- Minimal built-in Markdown renderer, zero third-party dependencies
- Exports to a static site you can host anywhere

| Command | Purpose |
| --- | --- |
| `prism doc web` | Serve on `127.0.0.1:8099` |
| `prism doc web -addr 0.0.0.0:8099` | Allow access from the local network |
| `prism doc export ./site` | Export a static site (`index.html` + one `.html` per doc) |
| `prism doc -h` | Show help |

Routes:

| Path | Content |
| --- | --- |
| `/` | Index with card navigation |
| `/doc/<file>.md` | Rendered page |
| `/raw/<file>.md` | Raw Markdown |

## Architecture

<p align="center">
  <img src="docs/architecture.svg" alt="Prism architecture: L1-L7 unidirectional layering" width="860">
</p>

Seven layers with **one-way** dependencies: L(n) depends only on L(n-1),
enforced by `archtest` through `go list -deps`.

| Layer | Package | Responsibility |
| --- | --- | --- |
| L1 transport | `pkg/net` | Byte stream to complete frames, TCP / in-process; no knowledge of command codes |
| L2 framing | `pkg/frame` | Frame to `(cmd, payloadStart)`, zero-copy; must not import protobuf |
| L3 session | `pkg/session` | Connections, identity binding, request/response pairing |
| L4 interaction | `pkg/interaction` | Context, Pipeline, Egress, Scheduler, Hook |
| L5 generation | `cmd/protoc-gen-prism` | descriptor + TOML to protocol glue |
| L6 assembly | `pkg/assembly` | Config + generated code to Runtime (Build never dials) |
| L7 business | `apps/<service>` | Your business code |

`pkg/cache` and `pkg/db` are **orthogonal, optional** infrastructure parallel to the
communication stack: L1-L5 must not import them, and they must not depend back on the
core, so both are reusable on their own.

## How a Call Flows

```text
business                     L4 interaction                L3 session
p.Svc<Peer>.Out.<Group>()    generated codec + seq      pair(cmd, seq)
      │                            │                          │
      └──► Egress.Call ────────────┴──► write ──► L2 frame ──► L1 net ──► TCP
                                                                        │
inbound: L1 net ──► L2 locate cmd ──► L3 (reply? wake waiter) ──► L4 pipeline
                                                                    │
                                             decode ──► Handler ──► encode reply
```

The codec, command constants and handler interfaces are generated from the
descriptor + TOML; there is no runtime reflection on the hot path.

## Directory as Service

```text
demo/
├── main.go                      app.MustRun(ctx)                    [first-gen]
├── prism.toml                   topology / ports / reconnect / cache [first-gen]
├── apps/                        one directory == one self-contained service
│   ├── echo/
│   │   ├── app.go               thin assembly shell                  [first-gen]
│   │   ├── proto/               echo.proto + echo.toml [hand]
│   │   │                        echo.pb.go + echo_prism.go [generated]
│   │   ├── controller/          inbound handlers, split per domain   [hand]
│   │   ├── api/                 [optional] cross-service contract    [hand]
│   │   ├── service/             [optional] heavy business engine     [hand]
│   │   └── utils/               [optional] service-private helpers   [hand]
│   └── echo_backup/             derived instance: app.go + controller/ only
└── internal/
    ├── common/                  consts / vars / errors / utils        [first-gen]
    └── gen/                     100% generated: rm -rf && prism gen   [generated]
        ├── p/prism.go           global facade p.Log / p.Svc<Name>
        └── app/run.go           assembly, start/stop order, graceful exit
```

Key properties:

- **Pure `.proto`, declarative TOML.** No custom proto options; command codes,
  directions, binding and periodicity live in the sibling `<svc>.toml`.
- **Thin services by default.** Scaffolding creates `app.go` + `controller/` + `proto/`;
  `api/`, `service/`, `utils/` are added only when a real need appears — no empty shells.
- **Derived instances.** `prism add iot-edge --role=client --proto=iot-core`
  reuses one protocol for the opposite role: the base comes from
  `apps/iot-core/proto`, the edge gets a role-specific glue package with
  message types re-exported.
- **One-way dependency DAG, enforced.** `prism check` statically verifies five
  rules (`main → internal/gen/app → apps/<svc> → internal/gen/p → apps/<svc>/{proto,api}`).
- **Idempotent generation.** `prism gen` formats Go output with `go/format`,
  rewrites only changed files (mtime preserved otherwise), and never overwrites
  `main.go`, `prism.toml`, `apps/*/app.go`, `controller/*` or `internal/common/*`.
- **Optional infrastructure is horizontal.** L1–L5 (`pkg/net`, `pkg/frame`,
  `pkg/session`, `pkg/interaction`, generator) never import `pkg/cache`, `pkg/db`
  or `pkg/assembly`; only L6 assembly and L7 business may use them.

## Examples

| Example | What it shows | Commands |
| --- | --- | --- |
| [`example/single-service`](example/single-service/) | Minimal `echo` server: one protocol, one controller | `make build` / `make check` / `make regen` |
| [`example/multi-service`](example/multi-service/) | Heavy service (`api/` + multi-file `controller/` + `service/` engine + `utils/`), light client, and a derived backup instance | `make build` / `make check` / `make regen` |

Both examples are generated by the CLI; only business files are hand-written.

## Documentation

| Document | Contents |
| --- | --- |
| [docs/GUIDE.md](docs/GUIDE.md) | **User guide**: quick start, four scenarios, cheat sheet |
| [docs/TOML.md](docs/TOML.md) | **TOML reference**: every contract and runtime key |
| [docs/USAGE.md](docs/USAGE.md) | **Main guide**: 0 Quickstart / 1 Intro / 2 TOML keys / 3 Usage scenarios |
| [docs/INSTALL.md](docs/INSTALL.md) | Install `prism` / `protoc` / `protoc-gen-go` / `protoc-gen-prism` |
| [docs/CLI.md](docs/CLI.md) | `init` / `add` / `gen` / `check` / `proxy` / `doctor` |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | L1–L7 layers, dependency DAG, optional infrastructure |
| [docs/PARADIGM.md](docs/PARADIGM.md) | Project paradigm: N services in one process, four-layer ownership |
| [docs/LAYOUT.md](docs/LAYOUT.md) | Per-file layout and ownership table |
| [docs/PATTERNS.md](docs/PATTERNS.md) | Patterns: dual-role protocol, temporary X/Y integration |
| [docs/RELEASE.md](docs/RELEASE.md) | Release process: checks, changelog, tag, verify |
| [docs/VERIFY.md](docs/VERIFY.md) | Verification: the eight checks behind `make verify` |
| [CHANGELOG.md](CHANGELOG.md) | Release history |

## Development

```bash
make cli          # build .bin/prism
make plugin       # build .bin/protoc-gen-prism
go test ./... -race
go vet ./...
make arch         # archtest: layer and isolation assertions
```

Repository layout: `pkg/{net,frame,session,interaction,assembly,cache,db}`,
`cmd/{prism,protoc-gen-prism}`, `archtest/`, `example/`, `docs/`.

## License

[MIT](LICENSE) © 2026 lucas-sw
