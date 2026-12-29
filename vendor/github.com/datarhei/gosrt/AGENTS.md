# AGENTS.md

What an agent (or a new contributor) should know before working on this repository.

## The project

gosrt (`github.com/datarhei/gosrt`, package `srt`) is a pure Go implementation of the SRT protocol, live mode only.

**It's an implementation of the protocol, not a rewrite or clone of libsrt in Go.** It takes interoperability with [libsrt](https://github.com/Haivision/srt) seriously, and it may take implementation details from libsrt, but it has its own design and API.

**libsrt is the reference for the protocol.** The available RFC draft ([draft-sharabayko-srt](https://haivision.github.io/srt-rfc/draft-sharabayko-srt.html)) is not up to date and sometimes ambiguous, so where it is, libsrt's behavior decides how the protocol works: packet formats, handshake, ACK/NAK, timing, defaults, statistics, and edge cases. Read libsrt's source (`srtcore/core.cpp`, `buffer_rcv.cpp`, `buffer_snd.cpp`, `congctl.cpp`, `socketconfig.cpp`) or its docs (`docs/API/API-socket-options.md`, `docs/API/statistics.md`, `docs/API/configuration-guidelines.md`), and say in the code comment what libsrt does when gosrt follows it (e.g. "as libsrt's CRcvBuffer::getAvailSize"). Where gosrt deliberately behaves differently, comment why.

The project is before 1.0.0: API breaks are allowed, but they have to be marked in the CHANGELOG, and transitions should be as smooth as possible for users.

## Layout

- Package `srt` (repository root): the public API.
  - `dial.go` (caller, `Dial`, `DialWithContext`), `listen.go` (listener, `Listen`, `Accept2`), `conn_request.go` (incoming handshake, `ConnRequest`, rejection reasons), `server.go` and `pubsub.go` (helpers for streaming servers).
  - `connection.go`: `srtConn`, one per connection. The core of the protocol: packet handling, ACK/NAK/ACKACK, KM, TSBPD time, close reasons.
  - `config.go` (`Config`, URL parsing, `Validate`, receive buffer sizing), `statistics.go`, `drift.go` (drift tracer), `log.go` (topic logger), `packet_conn.go` and `net*.go` (sockets, per-OS socket options).
- `congestion`: the `Sender`/`Receiver` interfaces, their statistics, and the optional interfaces (`ReceiverDropper`, `ReceiverPacketDropper`, `ReceiverBuffer`, `SenderFlowWindow`).
- `congestion/live`: the live congestion control. `send.go` (sender, flow window, too-late drop), `receive.go` (receiver, bounded receive buffer, ACK/NAK, delivery), `reorder.go` (LossMaxTTL), `drop.go` (DROPREQ).
- `packet`: wire format of packets and control information fields (handshake, ACK, NAK, KM, DROPREQ, shutdown).
- `circular` (sequence numbers with wraparound), `crypto` (AES-CTR, key wrap, PBKDF2), `fec` (row FEC packet filter), `net` (SYN cookie, IP helpers), `rand`.
- `contrib/client`, `contrib/server`: example tools, user-facing.
- `vendor`: vendored dependencies. Run `make vendor` (or `make update`) after changing `go.mod`.

## How a connection works

- `srtConn` runs three goroutines: `networkQueueReader` (packets from the network to `handlePacket`), `writeQueueReader` (packets from `Write` to the sender), and `ticker` (every 10 ms, drives the receiver's ACK/NAK/delivery and the sender).
- `pop()` is the only way out to the network: it encrypts, counts key material usage, adds FEC, and calls `onSend` (the dialer's or listener's `send`).
- Packets come from a `sync.Pool`. `Decommission()` returns the payload: control packets are decommissioned after sending, data packets stay in the sender until they're acknowledged or dropped. Don't use a packet after decommissioning it, and clone it if you keep it (the FEC reconstructor does).
- Times are microseconds since the connection's start (`getTimestamp()`, which reads the optional clock `srtConnConfig.now`, see the tests).
- Locks: `ackLock`, `cryptoLock`, `statisticsLock` in `srtConn`, one lock each in sender and receiver. The receiver calls its callbacks (`OnSendNAK`, `OnDeliver`, `OnBufferFull`, `OnSequenceDiscrepancy`) with its lock held; they must not call back into the receiver. That's why `close()` is called with `go` from there.
- The receive buffer is bounded (8192 packets by default, `ReceiverBufferSize`, capped by `FC`), derived from the configured MSS. Flow control works as in libsrt: the handshake announces `min(buffer, FC)`, every full ACK reports the room left, and the sender only sends while the receiver has room. See "Receive buffer and flow control" in the README.
- After a close, `Read`/`Write` return `io.EOF`; `Conn.CloseReason()` says why (`ErrClosed`, `ErrPeerShutdown`, `ErrPeerIdleTimeout`, `ErrSequenceDiscrepancy`, `ErrKeyMaterial`, `ErrHandshake`). Use `errors.Is`.

## Building and testing

- Go 1.26 (`go.mod`). CI runs `go test -race ./...` (`.github/workflows/go-tests.yml`). Locally: `make test`, `make vet`, `make lint` (staticcheck), `make commit` (vet, fmt, lint, test).
- Always run `go vet ./...`, `gofmt`, and the full `go test -race ./...` before proposing a commit. The root package takes about 20 to 30 seconds.
- Tests in the root package use fixed ports (mostly `127.0.0.1:6003`) and don't run in parallel. A test that fails while holding a port makes later tests fail too: look at the first failure.
- **No fixed sleeps in tests.** Wait for the event, with a timeout as a fallback. Helpers:
  - `helpers_test.go`: `recvBuffer` (a reader's buffer that signals when it has the expected bytes) and `waitOrFail`.
  - `tsbpd_wrap_unseen_test.go`: `fakeClock`, passed as `srtConnConfig.now`, for tests of the TSBPD time.
  - `memconn_test.go`: `newMemPair`/`newMemPairWith`, two connections linked in memory, as after a handshake, for tests in a `testing/synctest` bubble (fake time for tickers, timers, and `time.Now`). In a bubble the connection's ticker keeps the fake time running, so a blocked `Read` never deadlocks: always bound waits with `time.After`.
  - `fec_test.go`: `LossyProxy`, a UDP proxy that drops every n-th packet (or only original data packets) and adds a delay.
- Interop tests with libsrt (`fec_interop_test.go`, `flowwindow_interop_test.go`) use `srt-live-transmit` and are skipped if it isn't installed (e.g. `brew install srt`). Things to know about `srt-live-transmit`: it drops its input until its side of the connection is established (wait for the first ACKACK), it doesn't exit at the end of its input (send SIGINT), and its stdout is buffered (you can't see when the last chunk arrived).
- When you fix a bug, show that the new test fails without the fix (e.g. in a throwaway `git worktree`).

## Conventions

- **CHANGELOG.md** follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Every user-visible change gets an entry under "Unreleased" (Added, Changed, Deprecated, Removed, Fixed, Security), written for users, with the PR number if there is one, and "(breaking change)" for API breaks. Tests, CI, and refactoring don't get entries.
- **README.md** documents user-facing features and configuration. When you add a log topic, run `make logtopics` and update the list in the README.
- **Log topics** have the form `area:direction:type`, e.g. `control:recv:ACK:dump`, `data:recv:bufferfull`.
- **Code comments** explain why, and refer to libsrt or the SRT RFC draft (section numbers like "4.8.1. Packet Acknowledgement") where it applies.
- **Commit messages**: a short summary line in the imperative ("Limit drop requests to the receive buffer"), a blank line, then a body wrapped at about 70 characters that explains what was wrong and what the change does. **No `Co-Authored-By:`, `Authored-by:` or similar attribution lines.**

## Working with the maintainer

- Present a plan for a non-trivial change first and wait for approval before implementing it.
- After implementing, present a summary and the proposed commit message(s), and wait for approval before committing.
- Work on a branch, never commit directly on `main`. Merge into `main` (fast-forward) and delete branches only when asked. Never push unless asked.
- Split work into separate, self-contained commits when asked, each passing the tests. Never discard uncommitted work to do that (no `git checkout -- .` or `git reset --hard` on unsaved changes); build commits from the index (`git apply --cached`) or from saved patches. The maintainer's shell is zsh, which doesn't word-split `$VAR`.
- Reviews of pull requests check the change against the protocol as libsrt implements it and its interoperability with libsrt, and separate bugs a PR introduces from bugs that were there before.

## Known issues

Bugs that exist on `main` and are not fixed yet:

- Dialer: the induction handshake is never retransmitted.
- `handleKeepAlive` echoes every KEEPALIVE back, which would ping-pong between two peers that both echo.
- `handleACKACK` prunes old ACK numbers with a plain `<`, which isn't wrap-aware.
- The live sender's message number is always 1.
- `Write` returns `io.EOF` when the write queue is full (after part of the data was queued) and for a zero-length write. `ReadPacket` returns `io.EOF` for a packet that arrives out of order, although the connection is still open.

## Before 1.0

The API needs a clean-up before 1.0:

- Errors and close reasons: return `io.EOF` only for a graceful close by the peer (as the `io` package requires, unwrapped), and wrapped errors for everything else (like `net.ErrClosed`), then decide whether `CloseReason()` stays.
- Deprecated API (`Listener.Accept`, `ConnRequest.SetRejectionReason`).
- `Config` fields that are accepted but have no effect (`SendBufferSize`, `GroupConnect`, `IPv6Only`, `MessageAPI`, and others).
- Misspelled constants in package `packet` (`CRTLTYPE_DROPREQ`, `CRTLTYPE_PEERERROR`).
- The optional interfaces in package `congestion` could become part of the main interfaces.
