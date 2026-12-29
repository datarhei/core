# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). The versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html). Before 1.0.0, a minor version may contain breaking changes, which are marked as such. The date of a release is the date of its tag.

## [Unreleased]

## [v0.16.0] - 2026-12-28

Upgrade notes:

- `PktSendLoss` counts only the packets that the receiver reported as lost, as in libsrt. Packets that the sender drops because they're too late are counted in `PktSendDrop` only. Monitoring that relies on the old meaning has to be adjusted.
- The sender drops packets that haven't been acknowledged after the same time as libsrt, and `SendDropDelay` is 0 by default. With a latency of 2 s, a packet is dropped after 2.02 s instead of 3.52 s. To keep the old behaviour, set `SendDropDelay` to a quarter of the latency plus 1 s.
- A caller closes the connection to an HSv4 receiver (libsrt before v1.3) that doesn't send periodic NAK reports.
- The interface `congestion.Receiver` has a new method `SetRTT`. Own receiver implementations need it.

### Added

- `Dial` and `DialWithContext` return a `*RejectionError` if the listener rejects the connection. Its `Reason` is the `RejectionReason` the listener sent, e.g. `REJX_UNAUTHORIZED`. Use `errors.As` to get it. The text of the error is the same as before.
- The sender answers a NAK for packets that it doesn't have anymore, because they have been acknowledged or dropped as too late, with a drop request (DROPREQ), as libsrt, such that the receiver stops requesting them. It's logged on the topics `control:send:DROPREQ:dump` and `control:send:DROPREQ:cif`.
- `PktSendDropUnsent` and `ByteSendDropUnsent` in the statistics count the packets that the sender dropped because they were too late without having sent them, because the flow window held them back: the receiver had no room for them. They are included in `PktSendDrop`.
- `Config.LossMinTTL`, a min. packet reorder tolerance: the adaptive tolerance doesn't decay below it. `LossMinTTL` = `LossMaxTTL` keeps the tolerance fixed, a value in between lets it decay to a floor. `Config.Validate` requires `LossMinTTL` <= `LossMaxTTL`. It's not a libsrt option, so it can only be set in the config, not in an SRT URL (#198).

### Changed

- A listener rejects a caller that is a member of a group (connection bonding) with `REJ_GROUP`, as a libsrt built with bonding does without `SRTO_GROUPCONNECT`. Before, the request was passed to the application and could be accepted, but the caller dropped the connection right after the response (#200).
- As with HSv5, a caller requires an HSv4 receiver (libsrt before v1.3) to send periodic NAK reports (`PERIODICNAK`) and closes the connection otherwise. Without them, a packet whose NAK got lost was never retransmitted, because gosrt has no retransmission timeout, which libsrt only uses with such receivers.
- `PktSendLoss` counts the packets that the receiver reported as lost, as in libsrt. Packets that the sender drops because they're too late are only counted in `PktSendDrop` anymore. Monitoring that relies on the old meaning has to be adjusted.
- The sender drops packets that haven't been acknowledged after the same time as libsrt: the latency of the peer plus `SendDropDelay`, at least 1 s, plus 20 ms. Before, it was 1.25 times the latency plus `SendDropDelay`, and `SendDropDelay` was 1 s by default. It's 0 now, as in libsrt in live mode. With a latency of 2 s, the sender drops a packet after 2.02 s instead of 3.52 s, and doesn't retransmit packets anymore that the receiver drops anyway. To keep the old behaviour, set `SendDropDelay` to a quarter of the latency plus 1 s.
- With a reorder tolerance (`LossMaxTTL`), the periodic NAK doesn't report gaps that are still within the tolerance (fresh losses) anymore; they are reported when their TTL expires. libsrt reports them in the periodic NAK, so any reordering by more than the NAK interval (20 ms) was NAKed and retransmitted. A late packet ages only the gaps before it, so that a run of late packets from a slower path doesn't let the gaps it is still to fill expire. Both help when packets travel over several paths (link bonding) (#196).
- A gap within the reorder tolerance is reported when a retransmission requested any later wouldn't arrive before the missing packets are due (smoothed RTT plus 20 ms before the deadline), even if the tolerance isn't used up yet. At a low packet rate, the tolerance alone could report a real loss too late. The `congestion.Receiver` interface has a new method `SetRTT`, which the connection calls with the smoothed RTT; own receiver implementations need it (breaking change) (#199).

### Fixed

- On encrypted connections, a packet that was lost before a key switch and retransmitted after it was marked with the new key, although it was encrypted with the old one. The receiver decrypted it with the wrong key and delivered garbage. As in libsrt, a retransmission keeps the key it was encrypted with (#189).
- Retransmissions counted towards `KMRefreshRate` and `KMPreAnnounce`, so with many retransmissions the keys were switched earlier than configured. As in libsrt, only new packets count (#189).
- With an HSv4 peer (libsrt before v1.3), the sender dropped packets that weren't acknowledged too early, because the latency of the peer was taken as microseconds instead of milliseconds, e.g. after about 1 s instead of 3.5 s with a latency of 2 s. `MsSendTsbPdDelay` in the statistics now also shows the latency that has been agreed on with an HSv4 peer.
- Errors in an HSv4 handshake extension request were logged on `control:recv:HSRes:error`, and a STREAM flag in a response on `control:recv:HSReq:error`. They are logged on the topic of the message now.
- A key material response with the error 5 (`SRT_KM_S_BADCRYPTOMODE`), which libsrt with AES-GCM sends since v1.5.2, failed to parse, so the dial timed out. The dial now fails with an error that wraps `ErrKeyMaterial` ("the peer uses another cipher mode").
- Rejection reasons in error messages and logs, e.g. "connection rejected: REJECT (1004)", were shown in base 32, e.g. "REJECT (vc)". They are shown as decimal numbers now, as libsrt and the SRT RFC draft list them.
- Lost packets were retransmitted starting with the newest one. After an interruption longer than the latency, the receiver then got a packet that was already due and skipped all the older ones, although they were about to arrive. The oldest packets are retransmitted first now, as in libsrt.

## [v0.15.0] - 2026-12-24

Upgrade notes:

- The receive buffer is now bounded, by default to 8192 packets as in libsrt, and `ReceiverBufferSize` and `FC` take effect. Streams with more packets between their arrival and their delivery than the receive buffer holds (e.g. more than about 40 Mbit/s with a latency of 2 s) need a larger `ReceiverBufferSize`. See "Receive buffer and flow control" in the README for how to size it, and `PktRecvBufferFull` in the statistics for how to notice a receive buffer that is too small.
- `EnforcedEncryption` (the default) is now applied by the dialer and the listener, as in libsrt. A connection between peers whose passphrase settings don't match fails, where it may have been established before.
- `PktRecvDrop` and `ByteRecvDrop` count the packets that haven't been delivered, as in libsrt. Monitoring that relies on their old meaning has to be adjusted.
- The interfaces `Conn` and `ConnRequest` have new methods. Own implementations, e.g. mocks in tests, need them.
- `Config.Validate` rejects an `FC` below 32 and latencies above 65,535 ms. `ReceiveConfig.MaxDropDistance` of package `congestion/live` has been removed.
- The UDP socket's receive buffer is enlarged to 12,288,000 bytes by default. On Linux, the kernel caps it at `net.core.rmem_max`, which is often only 208 KiB. Raise it to get the full buffer, see "UDP socket buffers" in the README.

### Added

- `WriteAlignment` in the config lets `Write` send only multiples of it, e.g. 188 for MPEG-TS, and keep a shorter rest until the next `Write`, such that each packet carries whole MPEG-TS packets. Some receivers, e.g. SRS, reject other packets (#98).
- `PktRecvQueueFull` in the statistics counts the packets of a connection that have been dropped on their way from the UDP socket to the connection, because one of gosrt's queues was full (the receive queue of the listener or dialer, or the network queue of the connection).
- `UDPReceiveBufferSize` and `UDPSendBufferSize` (`udp_rcvbuf` and `udp_sndbuf` in an SRT URL) set the sizes of the UDP socket's buffers, as libsrt's `SRTO_UDP_RCVBUF` and `SRTO_UDP_SNDBUF`. The sizes that have been set are logged on the topics `listen` and `dial`.
- `PktRecvDuplicate` and `ByteRecvDuplicate` in the statistics count the packets that arrived while they already were in the receive buffer, e.g. because they have been retransmitted unnecessarily.
- `ConnRequest.SetReceiverLatency` and `ConnRequest.SetPeerLatency` let a listener set the latency of a single connection request before `Accept`, instead of the `ReceiverLatency` and `PeerLatency` of its config. As with the config, the larger of it and the latency the caller advertises is used. The values are limited to 0 to 65,535 ms, the range of the handshake. Own implementations of the `ConnRequest` interface need the new methods (breaking change) (#181).
- `Conn.CloseReason` returns why a connection has been closed: `ErrClosed`, `ErrPeerShutdown`, `ErrPeerIdleTimeout`, `ErrSequenceDiscrepancy`, `ErrKeyMaterial`, or `ErrHandshake`, possibly wrapped with details. Use `errors.Is` to check for it. `Read` and `Write` still return `io.EOF` after a close. Own implementations of the `Conn` interface need the new method (breaking change).
- The statistics report the packets that didn't fit into the receive buffer (`PktRecvBufferFull`, also counted in `PktRecvDrop`), the capacity of the receive buffer (`PktRecvBufSize`), and its available space (`ByteAvailRecvBuf`, the available packets times the MSS, as in libsrt).
- Packets that don't fit into the receive buffer are logged on the topic `data:recv:bufferfull`, the first one right away and later ones at most every 10 s.

### Changed

- Packets that are dropped because a queue is full are logged at most every 10 s, with the number of packets dropped since the last message, instead of once per packet.
- `PktRecvDrop` and `ByteRecvDrop` count the packets that haven't been delivered to the application, as in libsrt: packets that have been skipped because they didn't arrive in time or the sender dropped them (before, they were only counted in `PktRecvLost`), packets that couldn't be decrypted, and packets that didn't fit into the receive buffer. Belated packets (`PktRecvBelated`) and duplicates (`PktRecvDuplicate`) aren't counted anymore, so `PktRecvDrop` doesn't read like a loss when there is none. Monitoring that relies on the old meaning has to be adjusted (#150).
- The receive buffer is bounded, as in libsrt (#193). `ReceiverBufferSize` sets its size in bytes, converted into packets of the configured MSS minus 28 bytes, at least 32 packets and at most `FC`. By default, it holds 8192 packets. A packet that doesn't fit is dropped. If a packet is too far ahead to fit into the empty receive buffer, the connection is closed ("sequence discrepancy").
- A dialer checks the key material in the conclusion response (HSv5), as libsrt does. With `EnforcedEncryption` (the default), the dial fails with an error that wraps `ErrKeyMaterial` if the passphrase settings of the peers don't match: the peer has no or a different passphrase, doesn't encrypt, or responds with a different key. Without `EnforcedEncryption`, the connection is established anyway, and packets that can't be decrypted are dropped (#184).
- A listener applies `EnforcedEncryption`, as libsrt does. With it (the default), a request from a caller that encrypts is rejected with `REJ_UNSECURE` if no passphrase has been set on the request (before, `REJ_BADSECRET`), and with `REJ_BADSECRET` if the passphrase is wrong. `ConnRequest.Accept` returns an error that wraps `ErrKeyMaterial`. Without `EnforcedEncryption`, the connection is accepted anyway: the response tells the caller that its key can't be used, and the caller's packets are dropped. Whether a caller that doesn't encrypt is accepted is still up to the application, see `ConnRequest.IsEncrypted` (#184).
- An HSv4 caller repeats the handshake extension and key material requests every 500 ms until the peer responds, instead of sending them only once. As in libsrt, with `EnforcedEncryption` the connection is closed if the key material request isn't answered within the `ConnectionTimeout`, and a failed key exchange closes it only with `EnforcedEncryption` (#184).
- `Config.Validate` rejects an `FC` below 32, as libsrt does (breaking change) (#193).
- Flow control works as in libsrt. The handshake announces the size of the receive buffer as the flow window, unless `FC` is smaller, and a listener announces its own window instead of repeating the caller's. Every full ACK reports the room that is left in the receive buffer. The sender only sends new packets while the receiver has room for them, and drops packets that it held back for too long.
- `PktFlowWindow` in the statistics is the flow window the peer grants instead of `FC`, and `PktFlightSize` is the number of packets that have been sent but not acknowledged yet, instead of the number of packets that haven't been sent yet.
- `SendBufferSize` (`sndbuf`) has no effect, which is documented now. It's accepted for compatibility with libsrt, the sender's buffer is bounded by time.
- Drop requests (DROPREQ) only take the part of their range into account that is within the receive buffer, as in libsrt. Before, a request that reached more than `FC` packets past the ACK point was ignored completely.

### Removed

- `ReceiveConfig.MaxDropDistance` of the live congestion control (package `congestion/live`). The receive buffer limits the drop requests now (breaking change).

### Fixed

- With IPv6, the payload size is reduced to fit into the MSS with the 20 bytes larger IPv6 header, as in libsrt (1436 bytes with an MSS of 1500 bytes). Before, packets with the default payload size of 1456 bytes were 20 bytes larger than the MTU and were fragmented. The minimal MSS also depends on the IP version, as in libsrt.
- The error message of `Config.Validate` for a `PayloadSize` that doesn't fit into the MSS said "MSS - -12" instead of "MSS - 44".
- With FEC, the payload size is only reduced by the 4 bytes of the FEC header if the FEC packets wouldn't fit into the MSS otherwise, as in libsrt. Before, it was always reduced, e.g. from 1316 to 1312 bytes, such that the packets didn't carry whole MPEG-TS packets anymore.
- `Write` can be called concurrently, as for a `net.Conn`. Before, concurrent calls raced on the write buffer.
- After `Write` failed because the write queue was full, the data that hadn't been queued yet was sent with the next `Write`. It's discarded now.
- The contributed client waits at the end of its input until the SRT target has received and delivered all data, at most 5 seconds, instead of closing the connection right away, which discarded the data of about the last latency. The end of the input isn't reported as an error anymore.
- The contributed client sends data from `stdin` in whole blocks of 188-byte MPEG-TS packets, one per SRT packet. Before, it passed on whatever it read, which led to SRT packets that, e.g., SRS rejects (#98).
- The receive buffer of the UDP socket is enlarged to the size of the receive buffer, as in libsrt (12,288,000 bytes by default, the OS may cap it). With the OS default (e.g. 208 KiB on Linux), the kernel dropped packets when the receiver was busy, which showed up as losses and retransmissions (#91). The send buffer keeps the OS default.
- `PktRecvAvgBelatedTime` was always 0. As in libsrt, it's the moving average of how late belated packets are, in milliseconds (#150).
- A `Latency`, `ReceiverLatency` or `PeerLatency` larger than 65,535 ms wrapped around in the handshake, which carries them as 16 bits of milliseconds, e.g. 70 s became 4.464 s. `Config.Validate` rejects them now.
- A connection without a key delivered encrypted packets from the peer as they were. They are dropped now and counted in `PktRecvUndecrypt`, as libsrt does.
- A KM error response from the peer (no or a different passphrase) failed to parse, so the dial timed out instead of failing with a clear error (#184).
- With a peer with a smaller MSS, the configured `PayloadSize` was replaced by the largest payload that fits into that MSS, e.g. 1316 bytes became 1356 bytes. As in libsrt, the configured payload size is kept, unless it doesn't fit into the negotiated MSS (#184).
- A dialer processed a duplicate INDUCTION response again. It sent another conclusion request and, with a passphrase, created a new key, while the connection used the first one. A duplicate INDUCTION is now ignored (#185).
- A dialer processed handshake responses that arrived after its handshake had a result. A repeated CONCLUSION created another connection and could block the dialer's reader. They are now ignored and logged on the topic `handshake:recv:error`.
- A listener with a smaller MSS than the caller announced the caller's MSS in its conclusion response. The caller kept sending packets that were too large for the listener, and they got truncated. The listener now announces the smaller MSS, as libsrt does.
- A listener ignored a repeated conclusion handshake from a caller whose connection it had already accepted. A caller whose conclusion response got lost, e.g. libsrt, timed out. The listener now sends the response again, as libsrt does (#138).
- `Listen` rejected a host name in the address, e.g. `localhost:6000`, with "listen: invalid address" since v0.11.0. A host name is resolved again.
- The receive buffer could grow without bounds, e.g. when a packet with a timestamp far in the future blocked the delivery of all packets behind it, until the process ran out of memory (#193).
- A peer MTU of less than 76 bytes made the derived sizes wrap around, and a listener accepted the connection after it had rejected it (#193).
- If no data packet arrived around a wrap of the peer's timestamp, e.g. because the peer only sent keepalives, every later packet was timed 71.6 minutes off and was held forever or delivered without any latency (#197).
- `Write` on a closed connection reported success about every second time, and the data was lost.
- With a smaller MSS of the peer, the receive buffer had more packets than the flow window that had been announced in the handshake.

### Security

- An HSv4 listener crashed with a panic when the peer sent it a handshake extension or key material response after the handshake.
- A dialer with a passphrase sent its data unencrypted if the listener answered with a CONCLUSION instead of an INDUCTION, because that skipped the setup of the encryption. The dialer now only accepts a CONCLUSION after its own conclusion request (#185).
- On Windows, a single UDP datagram larger than the MSS stopped a listener or dialer. Such datagrams are now dropped, as libsrt does, and logged on the topic `packet:recv:error`. On other systems they were truncated and parsed (#188).

## [v0.14.0] - 2026-12-15

### Added

- `Config.BindToDevice` binds the UDP socket of a dialer or listener to a network interface (Linux `SO_BINDTODEVICE`, requires `CAP_NET_RAW`, no effect on other systems) (#160).
- `Config.LossMaxTTL` sets a reorder tolerance, as in libsrt. A gap in the received sequence numbers is reported with a NAK only after that many more packets have arrived, so packets that only arrive out of order are no longer retransmitted. The tolerance adapts to the reordering on the link, up to `LossMaxTTL`. With the default of 0 nothing changes (#170).

### Changed

- `SetDeadline`, `SetReadDeadline` and `SetWriteDeadline` now take effect. Before, they did nothing. Once a read deadline has passed, `Read` and `ReadPacket` fail with `os.ErrDeadlineExceeded`, and once a write deadline has passed, `Write` does too. Code that sets a deadline and doesn't extend it in time now gets these errors (#152).
- The FEC packet filter supports only row FEC. `Config.PacketFilter` is strictly validated and rejects configurations with column (2D) FEC. The filter is negotiated as in libsrt: parameters set on one side are taken over, conflicting parameters reject the connection with `REJ_FILTER`, and libsrt's defaults (`layout:staircase`, `arq:onreq`) are accepted (#180).
- The dependency on `github.com/benburkert/openpgp` is removed. `golang.org/x/net` is updated to v0.65.0 and `golang.org/x/sys` to v0.51.0 (#178, #191).
- contrib/client: In listener mode, a caller with the wrong stream ID or passphrase is rejected with `REJ_PEER` or `REJ_BADSECRET`, and the client exits with an error.

### Fixed

- A malformed FEC packet caused a panic that crashed the process (#180).
- Row FEC didn't interoperate with libsrt, and column FEC packets were treated as row packets. This rebuilt wrong packets and corrupted the stream. Column FEC packets from the peer are now ignored (#180).
- Received DROPREQ messages were ignored in live mode. The receiver kept requesting packets that the sender had dropped, and it could acknowledge past those gaps only at the playout time of a later packet. Packets that were already received stay scheduled for delivery (#171).
- Gaps covered by an accepted DROPREQ were still reported as losses after the reorder tolerance expired (#171).
- Packets that couldn't be decrypted, and unencrypted packets on an encrypted connection, were delivered to the application. Now they are dropped and counted as dropped, as in libsrt (#176).
- Packets that arrived below the ACK point were only counted as dropped. Now they are also counted as belated, as in libsrt (#183).
- `ByteRecvLate` added the header size of the belated packets instead of the late packets (#183).
- `MsRecvBuf` showed an outdated value while a gap was pending and after the receive buffer became empty. It now reports the timespan from the first to the last packet in the receive buffer plus one millisecond, as libsrt does (#183).
- `PktReorderTolerance` reported the configured value instead of the current tolerance, and `PktReorderDistance` was always 0 (#170).
- The drift tracer could get the timestamp wraparound of an ACKACK wrong. Delivery of the following packets was then delayed by about 4.29 seconds (#169).
- If two callers used the same socket ID, the listener silently dropped the second caller's handshake for as long as the first connection was open. Pending connections are now identified by remote address and socket ID (#174).

## [v0.13.0] - 2026-10-23

### Added

- `Config.PacketFilter` accepts the FEC packet filter, which rebuilds lost packets from FEC packets (#147).
- The drift tracer corrects the TSBPD time for clock drift between the peers, as libsrt does, so the effective latency no longer drifts away from the configured one on long-running connections. It is turned on with `Config.DriftTracer` (default `true`), which had no effect before (#166).
- The `PktRecvShutdown` statistics value counts the received SHUTDOWN packets (#163).

### Changed

- Update `golang.org/x/net` to v0.61.0 and `golang.org/x/sys` to v0.49.0 (#164, #165).

### Fixed

- The receiver ignored the clock offset of the peer. A caller delivered packets too early and a listener delivered them too late (#166).
- Two idle gosrt peers could hit their peer idle timeout, because repeated ACKs were suppressed completely. A confirmed ACK is now repeated once per second (#162).
- ACKACK packets had no payload, so libsrt peers logged an error for each one, and RTT calculation could go wrong. ACKACK now has a 4-byte padding, as in libsrt (#161).

## [v0.12.0] - 2026-10-02

### Added

- `DialWithContext` dials with a context, so dialing can be stopped right away (#151).
- `Config.ListenerControl` is called with the raw socket before it is bound, so callers can set any socket option, for example `SO_RCVBUF` (#144).
- The statistics values `PktRecvLate` and `ByteRecvLate` count the packets that arrived out of order but in time for delivery. `PktRecvLost` counts the packets that were actually lost.

### Changed

- Periodic ACKs that don't acknowledge new data are suppressed, as in libsrt. This greatly reduces control traffic on low bitrate connections (#153).
- HSREQ and HSRSP extension messages are ignored on HSv5 connections.
- Go 1.26 or newer is required.
- Update `golang.org/x/net` to v0.59.0, `golang.org/x/sys` to v0.48.0 and `github.com/stretchr/testify` to v1.12.1 (#137, #140, #141, #142, #143, #145, #146, #154, #155, #156, #157, #158).

### Fixed

- On macOS, a dual-stack wildcard listener (`:port`) never answered IPv4 callers, so the handshake didn't complete. A reply that can't be sent is now logged on the `packet:send:error` topic (#149).
- `PktRecvLoss` counted one packet too many for each gap.
- `PktRecvBelated` and `ByteRecvBelated` were always 0.
- `MsRecvBuf` often reported 0 (#139).
- Dialing could occasionally leak a goroutine.
- There was a data race between the handshake and `Stats`.

### Security

- A specially crafted handshake packet could cause a panic in a listener or dialer.

## [v0.11.0] - 2026-05-11

### Changed

- `Listen` accepts only an IP address as the host. A host name, e.g. `localhost:6000`, is rejected with "listen: invalid address" (breaking change).
- `Listen` uses an IPv4-only socket for an IPv4 address and an IPv6-only socket for an IPv6 address. On macOS, `0.0.0.0:port` no longer also listens on IPv6. Without an IP in the address, the socket listens on both.
- Go 1.25 or newer is required.
- Update `golang.org/x/sys` to v0.44.0 and add `golang.org/x/net` v0.53.0 (#130, #131, #134, #136).

### Fixed

- A listener with multiple IP addresses could reply from a different IP address than the one the packet arrived on, which confused the caller (#136).
- Dialing failed against peers with libsrt 1.3.0 or older, for example some cameras, because they don't fill in the destination socket ID in the conclusion response (#135).
- A handshake with an unknown extension type failed. Unknown extensions are now skipped, as libsrt does, so devices that send vendor-specific extensions can connect.
- `Dial` didn't stop its connection timeout timer when the handshake failed (#129).

## [v0.10.0] - 2026-02-20

### Added

- `ConnRequest.SocketId` returns the socket ID the connection will get, and `ConnRequest.PeerSocketId` returns the socket ID of the peer. Both are available before the request is accepted.

### Changed

- The default `PeerIdleTimeout` is now 5 seconds instead of 2 seconds.
- The receiver now reports every gap in the received sequence numbers in a periodic NAK, not only the first one. A NAK packet is capped at the maximum payload size, so if there are many gaps some may be left out of a single NAK.
- `live.ReceiveConfig.OnSendNAK` now receives a list of sequence numbers (`func(list []circular.Number)`) instead of a single `from, to` range (breaking change).
- `packet.CIF.Marshal` and `packet.Packet.MarshalCIF` now return an error (breaking change).
- Go 1.24 or newer is required.
- Update `golang.org/x/sys` to v0.41.0 and `github.com/stretchr/testify` to v1.11.1 (#100, #107, #113, #114, #116, #117, #118, #121, #124, #126).

### Removed

- The dependency on `golang.org/x/crypto` is removed. The standard library's `crypto/pbkdf2` is used instead.

### Fixed

- With high latency, a caller that repeated its handshake after its connection had already been accepted was treated as a new connection request, which broke the existing connection (#123).

## [v0.9.0] - 2025-02-20

### Changed

- Update `golang.org/x/crypto` to v0.33.0 and `golang.org/x/sys` to v0.30.0 (#83, #89, #92, #93).

### Fixed

- On encrypted connections, retransmitted packets were sent unencrypted (#94).

## [v0.8.0] - 2024-11-29

### Added

- `Config.AllowPeerIpChange` lets a connection accept packets from an address other than the peer's. By default (`false`), the listener now drops packets for an existing connection that come from an unexpected source address (#77).
- The handshake now supports the congestion control extension. The listener rejects connection requests that ask for a congestion control other than `live`, with `REJ_CONGESTION`.

### Changed

- The listener now generates socket IDs for accepted connections randomly and makes sure each one is not already in use (#78).
- The maximum passphrase length is now 80 characters, matching libsrt (#81).
- Update `golang.org/x/crypto` to v0.29.0, `golang.org/x/sys` to v0.27.0 and `github.com/stretchr/testify` to v1.10.0 (#65, #66, #69, #70, #73, #79, #80, #82).

### Fixed

- The receiver could send an ACK with a lower sequence number than an earlier ACK.
- Handshakes that carried the packet filter or group extension failed with an "unimplemented extension" error. These extensions are now skipped.
- A data race on the connection's round-trip time estimate.

## [v0.7.0] - 2024-07-08

### Added

- `Listener.Accept2` returns a `ConnRequest`, which can be accepted with `ConnRequest.Accept` or rejected with `ConnRequest.Reject`. This allows handling several connection requests concurrently. A request can be accepted or rejected only once (#62).

### Changed

- `Server` handles each connection request in its own goroutine, so `HandleConnect` can be called concurrently (#62).
- The listener ignores repeated handshake requests from a caller whose earlier request is still pending (#62).
- Update `golang.org/x/crypto` to v0.25.0 and `golang.org/x/sys` to v0.22.0 (#54, #63).

### Deprecated

- `Listener.Accept` is deprecated in favor of `Listener.Accept2` (#62).
- `ConnRequest.SetRejectionReason` is deprecated in favor of `ConnRequest.Reject` (#62).

### Fixed

- `Listener.Accept` could return a nil connection without an error when a request was rejected or failed (#62).
- `Dial` and `Listen` crashed when the peer sent a version 5 handshake without the handshake extension (#60).

## [v0.6.0] - 2024-03-19

### Added

- The packages `circular`, `congestion`, `congestion/live`, `crypto`, `net`, `packet` and `rand` are now public. Before this release they were internal.
- `Conn.ReadPacket` and `Conn.WritePacket` read and write whole SRT data packets. Using `ReadPacket` and `Read` on the same connection may lose data.

### Changed

- Update `golang.org/x/crypto` to v0.21.0, `golang.org/x/sys` to v0.18.0 and `github.com/stretchr/testify` to v1.9.0 (#46, #48, #49, #51).

## [v0.5.7] - 2024-01-15

### Changed

- Go 1.20 or newer is required.

## [v0.5.6] - 2024-01-15

### Added

- `ConnRequest.SetRejectionReason` sets the reason sent to the caller when the `AcceptFunc` rejects a connection. The `RejectionReason` type comes with the `REJ_*` and extended `REJX_*` constants. If no reason is set, `REJ_PEER` is sent (#42).

### Changed

- Update `golang.org/x/crypto` to v0.18.0 and `golang.org/x/sys` to v0.16.0 (#39, #40, #44, #45).
- contrib/server: The publish and subscribe channel is now the stream ID with the `publish:`/`subscribe:` prefix removed, used as-is instead of only its URL path.

### Fixed

- Calling `Listener.Accept` from several goroutines at the same time was unsafe. Connection requests shared and modified the listener's config, and when the listener closed only one waiting `Accept` returned.
- Several possible nil pointer panics were fixed. For example, calling methods on a dialed connection that was not established yet now returns an error or a zero value instead of panicking, and `Listen` now returns an error if it has no local address. Key material with a wrapped key of the wrong length, and an invalid salt, now return an error.

## [v0.5.5] - 2023-11-22

### Changed

- Update `golang.org/x/crypto` to v0.15.0 and `golang.org/x/sys` to v0.14.0 (#30, #31, #32, #33, #34, #37, #38).

### Fixed

- A race condition between disposing late packets and sending them to the network. Packets are now written to the network right away instead of through a send queue (#36).

## [v0.5.4] - 2023-08-07

### Added

- `Server.Listen` and `Server.Serve` split `Server.ListenAndServe` into two steps: `Listen` returns as soon as the listener is ready, and `Serve` accepts connections (#24).

### Changed

- Update `golang.org/x/crypto` to v0.12.0 and `golang.org/x/sys` to v0.11.0 (#27, #28).

### Fixed

- A race condition when reading the statistics of the sender and receiver (#26).

## [v0.5.3] - 2023-07-31

### Changed

- Socket IDs, initial packet sequence numbers and SYN cookie secrets are now generated with `crypto/rand` instead of `math/rand`.
- Update `golang.org/x/crypto` to v0.11.0 and `golang.org/x/sys` to v0.10.0 (#16, #17).

### Fixed

- Several race conditions when calling `Conn.Close()` (#21).
- Reading connection statistics while the connection was in use was a data race.
- The receiver could panic while computing a periodic ACK at the end of its packet list (#18).

## [v0.5.2] - 2023-06-19

### Fixed

- The Windows build in v0.5.1 failed to compile because of a syntax error.

## [v0.5.1] - 2023-06-19

### Added

- Experimental Windows support. This adds a dependency on `golang.org/x/sys` (v0.9.0).

### Changed

- `Config.UnmarshalURL` returns the address as `host:port` again, and `Config.MarshalURL` now takes that address (`host:port`) instead of separate host and port arguments. Together they are now symmetric (breaking change).

## [v0.5.0] - 2023-06-16

### Changed

- `Config.UnmarshalURL` returns the host and port as separate values (breaking change).
- Update `golang.org/x/crypto` to v0.10.0, `github.com/stretchr/testify` to v1.8.4 and `github.com/pkg/profile` to v1.7.0 (#1, #2, #3, #4, #5, #8, #10).

### Fixed

- `Read` on the receiver could block when some packets never arrived but later packets were already ready to be delivered. The receiver now skips ahead and ACKs the later packets.

## [v0.4.1] - 2022-12-25

### Changed

- Go 1.18 or newer is required.

### Fixed

- Data packet headers were not encoded and decoded correctly. Reading included the retransmission flag in the message number, and writing could let a large message number spill into the flag bits.

## [v0.4.0] - 2022-12-24

### Added

- Connections using SRT handshake v4 (HSv4) are supported, both for callers and for listeners.
- `Conn.Version` and `ConnRequest.Version` return the handshake version of a connection (4 or 5). HSv4 connections have no stream ID.
- contrib/client: `file://` can be used as an output target.
- contrib/client: The `-logtopics` flag enables log output.
- contrib/client: The `debug://` source generates test data, with an optional `bitrate` query parameter.
- contrib/server: HSv4 callers are accepted as publishers. Their stream is named after the client's address.

### Changed

- `Config.Validate` now has a pointer receiver (breaking change).
- contrib/client: Statistics are printed as JSON for both the reading and the writing connection.
- Update `golang.org/x/crypto` to v0.4.0.

## [v0.3.1] - 2022-10-28

### Fixed

- The link capacity estimation printed debug output to stdout for every probe packet.

## [v0.3.0] - 2022-10-28

### Added

- Interval-based statistics. `Statistics` now has the sub-structs `Accumulated`, `Interval` and `Instantaneous`. The interval is the time since the previous call to `Conn.Stats` with the same `Statistics` value, so you choose the interval yourself.
- New statistics values: the send and receive rates, the send and receive loss rates, the estimated link capacity, the received retransmitted bytes, and the packet reorder tolerance.
- The estimated link capacity and the receiving rate are now sent to the peer in ACK packets.
- `PubSub.Publish` and `PubSub.Subscribe` accept connections created with `Dial`.

### Changed

- `Conn.Stats` takes a `*Statistics` to fill in and no longer returns a value. Several statistics fields were renamed, e.g. `PktSndLoss` to `PktSendLoss` and `PktRcvDrop` to `PktRecvDrop` (breaking change).
- `Listen` sets `SO_REUSEADDR` on the listening socket.
- Update `golang.org/x/crypto` to v0.1.0 and `github.com/stretchr/testify` to v1.8.1.

### Fixed

- The TSBPD delays were not negotiated correctly in the handshake. Both sides used one delay, the largest advertised value with a minimum of 120ms. Now the receive delay and the peer delay are negotiated separately, starting from `Config.ReceiverLatency` and `Config.PeerLatency`. The negotiated values are reported in the statistics.
- The sender's too-late packet drop threshold ignored the latency. It is now 125% of the peer latency plus `Config.SendDropDelay`, at least 1 second.

## [v0.2.0] - 2022-08-11

### Changed

- `Config.UnmarshalURL` also returns the host part of the parsed URL (breaking change).

### Fixed

- Encrypted connections did not switch to the new key after the peer sent a key refresh. Key handling was also not safe for concurrent use.

## [v0.1.2] - 2022-07-08

### Fixed

- Dialer and listener stopped reading from the network when their receive queue was full. Such packets are now dropped and logged.
- Sending a packet without payload caused a panic. Such packets are now discarded.
- contrib/server: Stopping the server with an interrupt reported an error, exited with status 2 and did not write the profile requested with `-profile`.

## [v0.1.1] - 2022-06-16

### Changed

- contrib/server: The `-profile` flag selects the kind of profile to record (cpu, mem, allocs, heap, rate, mutex, block, thread, trace).

### Fixed

- Data races when closing connections and when establishing connections with `Dial` and `Listen`.

## [v0.1.0] - 2022-06-15

### Added

- Initial release: an implementation of the SRT protocol in pure Go, aimed at live streaming, with the caller-listener handshake, message mode, timestamp-based packet delivery (TSBPD), too-late packet drop (TLPKTDROP), live congestion control (LiveCC), NAK and periodic NAK, and encryption with key refresh.
- `Dial` for callers and `Listen` for listeners. Connections implement `net.Conn`.
- `Server` and `PubSub` build publish/subscribe streaming servers with RTMP-like semantics (`PUBLISH`, `SUBSCRIBE`, `REJECT`).
- `Config` with SRT socket options, `DefaultConfig` and `Validate`, and parsing from and writing to `srt://` URLs and query strings.
- Connection statistics via `Conn.Stats`.
- Topic-based logging via `NewLogger`.
- Example client and server in contrib/client and contrib/server.

[Unreleased]: https://github.com/datarhei/gosrt/compare/v0.16.0...HEAD
[v0.16.0]: https://github.com/datarhei/gosrt/compare/v0.15.0...v0.16.0
[v0.15.0]: https://github.com/datarhei/gosrt/compare/v0.14.0...v0.15.0
[v0.14.0]: https://github.com/datarhei/gosrt/compare/v0.13.0...v0.14.0
[v0.13.0]: https://github.com/datarhei/gosrt/compare/v0.12.0...v0.13.0
[v0.12.0]: https://github.com/datarhei/gosrt/compare/v0.11.0...v0.12.0
[v0.11.0]: https://github.com/datarhei/gosrt/compare/v0.10.0...v0.11.0
[v0.10.0]: https://github.com/datarhei/gosrt/compare/v0.9.0...v0.10.0
[v0.9.0]: https://github.com/datarhei/gosrt/compare/v0.8.0...v0.9.0
[v0.8.0]: https://github.com/datarhei/gosrt/compare/v0.7.0...v0.8.0
[v0.7.0]: https://github.com/datarhei/gosrt/compare/v0.6.0...v0.7.0
[v0.6.0]: https://github.com/datarhei/gosrt/compare/v0.5.7...v0.6.0
[v0.5.7]: https://github.com/datarhei/gosrt/compare/v0.5.6...v0.5.7
[v0.5.6]: https://github.com/datarhei/gosrt/compare/v0.5.5...v0.5.6
[v0.5.5]: https://github.com/datarhei/gosrt/compare/v0.5.4...v0.5.5
[v0.5.4]: https://github.com/datarhei/gosrt/compare/v0.5.3...v0.5.4
[v0.5.3]: https://github.com/datarhei/gosrt/compare/v0.5.2...v0.5.3
[v0.5.2]: https://github.com/datarhei/gosrt/compare/v0.5.1...v0.5.2
[v0.5.1]: https://github.com/datarhei/gosrt/compare/v0.5.0...v0.5.1
[v0.5.0]: https://github.com/datarhei/gosrt/compare/v0.4.1...v0.5.0
[v0.4.1]: https://github.com/datarhei/gosrt/compare/v0.4.0...v0.4.1
[v0.4.0]: https://github.com/datarhei/gosrt/compare/v0.3.1...v0.4.0
[v0.3.1]: https://github.com/datarhei/gosrt/compare/v0.3.0...v0.3.1
[v0.3.0]: https://github.com/datarhei/gosrt/compare/v0.2.0...v0.3.0
[v0.2.0]: https://github.com/datarhei/gosrt/compare/v0.1.2...v0.2.0
[v0.1.2]: https://github.com/datarhei/gosrt/compare/v0.1.1...v0.1.2
[v0.1.1]: https://github.com/datarhei/gosrt/compare/v0.1.0...v0.1.1
[v0.1.0]: https://github.com/datarhei/gosrt/releases/tag/v0.1.0
