# GoSRT

Implementation of the SRT protocol in pure Go with minimal dependencies.

<p align="left">
  <a href="http://srtalliance.org/">
    <img alt="SRT" src="https://github.com/datarhei/misc/blob/main/img/gosrt.png?raw=true" width="600"/>
  </a>
</p>

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
![Tests](https://github.com/datarhei/gosrt/actions/workflows/go-tests.yml/badge.svg)
[![codecov](https://codecov.io/gh/datarhei/gosrt/branch/main/graph/badge.svg?token=90YMPZRAFK)](https://codecov.io/gh/datarhei/gosrt)
[![Go Report Card](https://goreportcard.com/badge/github.com/datarhei/gosrt)](https://goreportcard.com/report/github.com/datarhei/gosrt)
[![PkgGoDev](https://pkg.go.dev/badge/github.com/datarhei/gosrt)](https://pkg.go.dev/github.com/datarhei/gosrt)

- [SRT reference implementation](https://github.com/Haivision/srt)
- [SRT RFC](https://haivision.github.io/srt-rfc/draft-sharabayko-srt.html)
- [SRT Technical Overview](https://github.com/Haivision/srt/files/2489142/SRT_Protocol_TechnicalOverview_DRAFT_2018-10-17.pdf)

## Implementations

This implementation of the SRT protocol has live streaming of video/audio in mind. Because of this, the buffer mode and File Transfer
Congestion Control (FileCC) are not implemented.

|     |                                           |
| --- | ----------------------------------------- |
| ✅  | Handshake v4 and v5                       |
| ✅  | Message mode                              |
| ✅  | Caller-Listener Handshake                 |
| ✅  | Timestamp-Based Packet Delivery (TSBPD)   |
| ✅  | Too-Late Packet Drop (TLPKTDROP)          |
| ✅  | Live Congestion Control (LiveCC)          |
| ✅  | NAK and Peridoc NAK                       |
| ✅  | Encryption                                |
| ✅  | Packet Filtering (FEC)                    |
| ❌  | Buffer mode                               |
| ❌  | Rendezvous Handshake                      |
| ❌  | File Transfer Congestion Control (FileCC) |
| ❌  | Connection Bonding                        |

The parts that are implemented are based on what has been published in the SRT RFC.

## Requirements

A Go version of 1.25+ is required.

## Installation

```shell
go get github.com/datarhei/gosrt
```

## Caller example

```go
import "github.com/datarhei/gosrt"

conn, err := srt.Dial("srt", "golang.org:6000", srt.Config{
    StreamId: "...",
})
if err != nil {
    // handle error
}

buffer := make([]byte, 2048)

for {
    n, err := conn.Read(buffer)
    if err != nil {
        // handle error
    }

    // handle received data
}

conn.Close()
```

In the `contrib/client` directory you'll find a complete example of a SRT client.

## Forward Error Correction (FEC)

Forward Error Correction (FEC) adds redundancy to the data stream, allowing the receiver to rebuild lost packets without needing them to be retransmitted. This is especially useful in high-latency or extremely lossy networks (such as satellite or microwave links) where traditional ARQ (retransmission) would take too long or be inefficient.

GoSRT implements the row (one-dimensional) part of the built-in SRT FEC packet filter, based on the [SMPTE 2022-1-2007 standard](https://github.com/Haivision/srt/blob/master/docs/features/packet-filtering-and-fec.md). It is compatible with libsrt (v1.4 and later).

You can enable FEC by providing a `PacketFilter` configuration string. The syntax is:
`fec,cols:<N>[,rows:1][,layout:<even|staircase>][,arq:<always|onreq|never>]`

- **`cols`** (required): The number of data packets in a row. An FEC packet is sent after each row. Must be between 2 and 1024.
- **`rows`**: Only `1` (row FEC) is supported. Column (2D) FEC is rejected, and column FEC packets from a peer are ignored.
- **`layout`**: Accepted for compatibility. It has no effect with row FEC.
- **`arq`**: Accepted for compatibility. The GoSRT receiver always behaves as `always`: it reports losses right away, even if FEC is able to recover them.

The filter is negotiated during the HSv5 handshake: parameters that are set on only one side are taken over from the other side. If both sides set a parameter to different values, the connection is rejected (`REJ_FILTER`). If only one side has configured a filter, the connection is established without FEC. The `PacketFilter` of a listener applies to all of its connections.

### Example

```go
import "github.com/datarhei/gosrt"

config := srt.DefaultConfig()

// Enable row FEC with 5 columns.
// This means for every 5 data packets, 1 redundant FEC packet is sent.
config.PacketFilter = "fec,cols:5"

conn, err := srt.Dial("srt", "golang.org:6000", config)
if err != nil {
    // handle error
}
```

## Listener example

```go
import "github.com/datarhei/gosrt"

ln, err := srt.Listen("srt", ":6000", srt.Config{...})
if err != nil {
    // handle error
}

for {
    req, err := ln.Accept2()
    if err != nil {
        // handle error
    }

    go func(req ConnRequest) {
        // check connection request by inspecting the connection request
        // and either rejecting it ...

        if somethingIsWrong {
            req.Reject(srt.REJ_PEER)
            return
        }

        // ... or accepting it ...

        conn, err := req.Accept()
        if err != nil {
            return
        }

        // ... and decide whether it is a publishing or subscribing connection.

        if publish {
            handlePublish(conn)
        } else {
            handleSubscribe(conn)
        }
    }(req)
}
```

In the `contrib/server` directory you'll find a complete example of a SRT server. For your convenience
this module provides the `Server` type which is a light framework for creating your own SRT server. The
example server is based on this type.

## Contributed client

In the `contrib/client` directory you'll find an example implementation of a SRT client.

Build the client application with

```shell
cd contrib/client && go build
```

The application requires only two options:

| Option  | Description          |
| ------- | -------------------- |
| `-from` | Address to read from |
| `-to`   | Address to write to  |

Both options accept an address. Valid addresses are: `-` for `stdin`, resp. `stdout`, a `srt://` address, or an `udp://` address.

From `stdin`, the client reads in whole blocks of 188-byte MPEG-TS packets, such that each block is sent in one SRT packet: 1316 bytes (7 MPEG-TS packets), or less if the payload size of the SRT target is smaller. Some receivers, e.g. SRS, reject SRT packets with a length that isn't a multiple of 188 bytes. From `udp://` and `srt://`, the packets are passed on as they arrive.

At the end of the input, the client waits until the SRT target has received and delivered all data (at most 5 seconds) before it closes the connection. As in libsrt in live mode, closing a connection discards the data that hasn't been delivered yet.

### SRT URL

A SRT URL is of the form `srt://[host]:[port]/?[options]` where options are in the form of a `HTTP` query string. These are the
known options (similar to [srt-live-transmit](https://github.com/Haivision/srt/blob/master/docs/apps/srt-live-transmit.md)):

| Option               | Values                 | Description                                                                                                                                                                                          |
| -------------------- | ---------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `mode`               | `listener` or `caller` | Enforce listener or caller mode.                                                                                                                                                                     |
| `congestion`         | `live`                 | Congestion control. Currently only `live` is supported.                                                                                                                                              |
| `conntimeo`          | `ms`                   | Connection timeout.                                                                                                                                                                                  |
| `drifttracer`        | `bool`                 | Enable drift tracer. Corrects the delivery time for the clock drift between the peers.                                                                                                               |
| `enforcedencryption` | `bool`                 | Accept connection only if both parties have encryption enabled.                                                                                                                                      |
| `fc`                 | `bytes`                | Flow control window size.                                                                                                                                                                            |
| `inputbw`            | `bytes`                | Input bandwidth. Ignored.                                                                                                                                                                            |
| `iptos`              | 0...255                | IP socket type of service. Broken.                                                                                                                                                                   |
| `ipttl`              | 1...255                | Defines IP socket "time to live" option. Broken.                                                                                                                                                     |
| `ipv6only`           | `bool`                 | Use IPv6 only. Not implemented.                                                                                                                                                                      |
| `kmpreannounce`      | `packets`              | Duration of Stream Encryption key switchover.                                                                                                                                                        |
| `kmrefreshrate`      | `packets`              | Stream encryption key refresh rate.                                                                                                                                                                  |
| `latency`            | `ms`                   | Maximum accepted transmission latency.                                                                                                                                                               |
| `lossmaxttl`         | `packets`              | Max. packet reorder tolerance. A gap is reported with a NAK only after that many more packets arrived. The tolerance adapts to the reordering on the link, as in libsrt. Default: 0 (immediate NAK). |
| `maxbw`              | `bytes`                | Bandwidth limit. Ignored.                                                                                                                                                                            |
| `mininputbw`         | `bytes`                | Minimum allowed estimate of `inputbw`.                                                                                                                                                               |
| `messageapi`         | `bool`                 | Enable SRT message mode. Must be `false`.                                                                                                                                                            |
| `mss`                | 76...                  | MTU size.                                                                                                                                                                                            |
| `nakreport`          | `bool`                 | Enable periodic NAK reports.                                                                                                                                                                         |
| `oheadbw`            | 10...100               | Limits bandwidth overhead. Percents. Ignored.                                                                                                                                                        |
| `packetfilter`       | `string`               | Set up the packet filter. Not implemented.                                                                                                                                                           |
| `passphrase`         | `string`               | Password for the encrypted transmission.                                                                                                                                                             |
| `payloadsize`        | `bytes`                | Maximum payload size.                                                                                                                                                                                |
| `pbkeylen`           | `16`, `24`, or `32`    | Crypto key length in bytes.                                                                                                                                                                          |
| `peeridletimeo`      | `ms`                   | Peer idle timeout.                                                                                                                                                                                   |
| `peerlatency`        | `ms`                   | Minimum receiver latency to be requested by sender.                                                                                                                                                  |
| `rcvbuf`             | `bytes`                | Receiver buffer size.                                                                                                                                                                                |
| `rcvlatency`         | `ms`                   | Receiver-side latency.                                                                                                                                                                               |
| `sndbuf`             | `bytes`                | Sender buffer size.                                                                                                                                                                                  |
| `snddropdelay`       | `ms`                   | Extra delay before the sender drops packets that haven't been acknowledged. Default 0, as in libsrt.                                                                                                 |
| `streamid`           | `string`               | Stream ID (settable in caller mode only, visible on the listener peer).                                                                                                                              |
| `tlpktdrop`          | `bool`                 | Drop too late packets.                                                                                                                                                                               |
| `transtype`          | `live`                 | Transmission type. Must be `live`.                                                                                                                                                                   |
| `tsbpdmode`          | `bool`                 | Enable timestamp-based packet delivery mode.                                                                                                                                                         |

Options of `Config` that aren't libsrt options have no URL parameter, so that SRT URLs stay compatible with libsrt-based tools:

- `LossMinTTL` (packets): min. packet reorder tolerance. The adaptive tolerance (`lossmaxttl`) doesn't decay below this value. It must not be larger than `LossMaxTTL`; `LossMinTTL` = `LossMaxTTL` keeps the tolerance fixed. Useful when packets travel over several paths (link bonding), where long in-order runs over one path are normal and a decayed tolerance would NAK the next reorder burst. Default: 0.

### Usage

Reading from a SRT sender and play with `ffplay`:

```shell
./client -from "srt://127.0.0.1:6001/?mode=listener&streamid=..." -to - | ffplay -f mpegts -i -
```

Reading from UDP and sending to a SRT server:

```shell
./client -from udp://:6000 -to "srt://127.0.0.1:6001/?mode=caller&streamid=..."
```

Simulate point-to-point transfer on localhost. Open one console and start `ffmpeg` (you need at least version 4.3.2, built with SRT enabled) to send to an UDP address:

```shell
ffmpeg \
    -f lavfi \
    -re \
    -i testsrc2=rate=25:size=640x360 \
    -codec:v libx264 \
    -b:v 1024k \
    -maxrate:v 1024k \
    -bufsize:v 1024k \
    -preset ultrafast \
    -r 25 \
    -g 50 \
    -pix_fmt yuv420p \
    -flags2 local_header \
    -f mpegts \
    "udp://127.0.0.1:6000?pkt_size=1316"
```

In another console read from the UDP and start a SRT listenr:

```shell
./client -from udp://:6000 -to "srt://127.0.0.1:6001/?mode=listener&streamid=foobar"
```

In the third console connect to that stream and play the video with `ffplay`:

```shell
./client -from "srt://127.0.0.1:6001/?mode=caller&streamid=foobar" -to - | ffplay -f mpegts -i -
```

## Contributed server

In the `contrib/server` directory you'll find an example implementation of a SRT server. This server allows you to publish
a stream that can be read by many clients.

Build the client application with

```shell
cd contrib/server && go build
```

The application has these options:

| Option        | Default   | Description                                |
| ------------- | --------- | ------------------------------------------ |
| `-addr`       | required  | Address to listen on                       |
| `-app`        | `/`       | Path prefix for streamid                   |
| `-token`      | (not set) | Token query param for streamid             |
| `-passphrase` | (not set) | Passphrase for de- and enrcypting the data |
| `-logtopics`  | (not set) | Topics for the log output                  |
| `-profile`    | `false`   | Enable profiling                           |

This example server expects the streamID (without any prefix) to be an URL path with optional query parameter, e.g. `/live/stream`. If the `-app`
option is used, then the path must start with that path, e.g. the value is `/live` then the streamID must start with that value. The `-token`
option can be used to define a token for that stream as some kind of access control, e.g. with `-token foobar` the streamID might look like
`/live/stream?token=foobar`.

Use `-passphrase` in order to enable and enforce encryption.

Use `-logtopics` in order to write debug output. The value are a comma separated list of topics you want to be written to `stderr`, e.g. `connection,listen`. Check the [Logging](#logging) section in order to find out more about the different topics.

Use `-profile` in order to write a CPU profile.

### StreamID

In SRT the StreamID is used to transport somewhat arbitrary information from the caller to the listener. The provided example server uses this
machanism to decide who is the sender and who is the receiver. The server must know if the connecting client wants to publish a stream or
if it wants to subscribe to a stream.

The example server looks for the `publish:` prefix in the StreamID. If this prefix is present, the server assumes that it is the receiver
and the client will send the data. The subcribing clients must use the same StreamID (withouth the `publish:` prefix) in order to be able to
receive data.

If you implement your own server you are free to interpret the streamID as you wish.

### Usage

Running a server listening on port 6001 with defaults:

```shell
./server -addr ":6001"
```

Now you can use the contributed client to publish a stream:

```shell
./client -from ... -to "srt://127.0.0.1:6001/?mode=caller&streamid=publish:/live/stream"
```

or directly from `ffmpeg`:

```shell
ffmpeg \
    -f lavfi \
    -re \
    -i testsrc2=rate=25:size=640x360 \
    -codec:v libx264 \
    -b:v 1024k \
    -maxrate:v 1024k \
    -bufsize:v 1024k \
    -preset ultrafast \
    -r 25 \
    -g 50 \
    -pix_fmt yuv420p \
    -flags2 local_header \
    -f mpegts \
    -transtype live \
    "srt://127.0.0.1:6001?streamid=publish:/live/stream"
```

If the server is not on localhost, you might adjust the `peerlatency` in order to avoid packet loss: `-peerlatency 1000000`.

Now you can play the stream:

```shell
ffplay -f mpegts -transtype live -i "srt://127.0.0.1:6001?streamid=/live/stream"
```

You will most likely first see some error messages from `ffplay` because it tries to make sense of the received data until a keyframe arrives. If you
get more errors during playback, you might increase the receive buffer by adding e.g. `-rcvlatency 1000000` to the command line.

### Encryption

The stream can be encrypted with a passphrase. First start the server with a passphrase. If you are using `srt-live-transmit`, the passphrase has to be at least 10 characters long otherwise it will not be accepted.

```shell
./server -addr :6001 -passphrase foobarfoobar
```

Send an encrpyted stream to the server:

```shell
ffmpeg \
    -f lavfi \
    -re \
    -i testsrc2=rate=25:size=640x360 \
    -codec:v libx264 \
    -b:v 1024k \
    -maxrate:v 1024k \
    -bufsize:v 1024k \
    -preset ultrafast \
    -r 25 \
    -g 50 \
    -pix_fmt yuv420p \
    -flags2 local_header \
    -f mpegts \
    -transtype live \
    "srt://127.0.0.1:6001?streamid=publish:/live/stream&passphrase=foobarfoobar"
```

Receive an encrypted stream from the server:

```shell
ffplay -f mpegts -transtype live -i "srt://127.0.0.1:6001?streamid=/live/stream&passphrase=foobarfoobar"
```

You will most likely first see some error messages from `ffplay` because it tries to make sense of the received data until a keyframe arrives. If you
get more errors during playback, you might increase the receive buffer by adding e.g. `-rcvlatency 1000000` to the command line.

## Encryption

A connection is encrypted with AES if a passphrase is set (10 to 80 bytes). The key is exchanged in the handshake (HSv5), or right after it (HSv4).

A caller sets the passphrase in its config. `PBKeylen` selects the key length (16, 24, or 32 bytes):

```go
config := srt.DefaultConfig()
config.Passphrase = "foobarfoobar"

conn, err := srt.Dial("srt", "127.0.0.1:6000", config)
if errors.Is(err, srt.ErrKeyMaterial) {
    // The passphrase settings of the peers don't match
}
```

A listener sets the passphrase per connection request, so it can choose it e.g. by the stream ID. Whether a caller that doesn't encrypt is accepted is up to the application:

```go
req, err := ln.Accept2()
if err != nil {
    // handle error
}

if !req.IsEncrypted() {
    // The caller doesn't encrypt: accept or reject it
    req.Reject(srt.REJ_UNSECURE)
    return
}

if err := req.SetPassphrase("foobarfoobar"); err != nil {
    // The passphrase doesn't match the caller's. With EnforcedEncryption,
    // Accept rejects the request with REJ_BADSECRET.
}

conn, err := req.Accept()
```

`EnforcedEncryption` (the default) decides what happens if the passphrase settings of the peers don't match, as in libsrt:

| | With `EnforcedEncryption` | Without `EnforcedEncryption` |
|---|---|---|
| HSv5 caller, the listener has no or a different passphrase, or doesn't encrypt | `Dial` fails with an error that wraps `ErrKeyMaterial` | The connection is established |
| Listener, no passphrase has been set on the request | The request is rejected with `REJ_UNSECURE`, `Accept` returns an error that wraps `ErrKeyMaterial` | The connection is accepted, and the caller is told that its key can't be used |
| Listener, the passphrase is wrong | The request is rejected with `REJ_BADSECRET` | The same as above |
| HSv4 caller, the key exchange fails or isn't answered within the `ConnectionTimeout` | The connection is closed, `CloseReason` returns an error that wraps `ErrKeyMaterial` | The connection stays open |

A connection whose packets can't be decrypted drops them and counts them in `PktRecvUndecrypt` in the statistics, as libsrt does. The same applies to unencrypted packets on an encrypted connection, and to encrypted packets on a connection without a key.

## Writing data

`Conn.Write` treats the data as a stream: it splits it into packets of the payload size (`PayloadSize`, 1456 bytes by default, 1436 bytes with IPv6, see below) and sends the rest in a shorter packet. This is different from libsrt, which sends each write in a single packet and rejects a write that doesn't fit into one. `Write` may be called concurrently, each call is sent as a whole.

Many receivers expect MPEG-TS in SRT packets that carry whole MPEG-TS packets of 188 bytes, and some, e.g. SRS, reject other packets. With the default payload size, a write of more than 1456 bytes is split into packets that aren't a multiple of 188 bytes, even if the data is. There are two ways to avoid that:

- Write blocks of whole MPEG-TS packets that fit into one SRT packet, e.g. 1316 bytes (7 MPEG-TS packets), as libsrt applications like ffmpeg do.
- Set **`WriteAlignment`** to 188. `Write` then only sends multiples of 188 bytes, 1316 bytes per packet with the default payload size, and keeps a rest that is shorter until the next `Write`. A rest that is left when the connection is closed is discarded.

```go
config := srt.DefaultConfig()
config.WriteAlignment = 188 // MPEG-TS
```

`WriteAlignment` must not be larger than `PayloadSize`. It's not an SRT option and can't be set in an SRT URL. `WritePacket` sends packets as they are.

The payload size is reduced if a packet wouldn't fit into the MSS (`MSS`, 1500 bytes by default) otherwise, i.e. into the MTU of the network: if the peer announces a smaller MSS, and with IPv6, whose header is 20 bytes larger than the one of IPv4 (1436 bytes instead of 1456 bytes), as in libsrt. An IPv4-mapped IPv6 address counts as IPv4. A reduction is logged on the topic `dial` or `listen`.

## Receive buffer and flow control

Received packets wait in the receive buffer until they are due for delivery (the latency), and while lost packets are recovered. As in libsrt, the receive buffer is bounded:

- By default, it holds 8192 packets (`congestion.DefaultBufferPackets`, libsrt's default). With a payload of 1316 bytes, that's about 86 Mbit on the way between the arrival and the delivery of the packets.
- **`ReceiverBufferSize`** (`rcvbuf` in an SRT URL) sets the size in bytes. It's converted into packets of the MSS minus 28 bytes for the IP and UDP headers (1472 bytes with the default MSS of 1500), at least 32 packets, and capped at `FC`.
- **`FC`** (`fc`) is the flow control window in packets. It must be at least 32, the default is 25600.

Unlike in libsrt, the order in which `ReceiverBufferSize` and `FC` are set doesn't matter. `SendBufferSize` (`sndbuf`) is accepted for compatibility with libsrt, but it has no effect: the sender's buffer is bounded by time, because packets that can't be delivered in time anymore are dropped.

A packet that doesn't fit into the receive buffer is dropped. If the buffer is empty and a packet is too far ahead to fit into it, receiving can't continue and the connection is closed, as in libsrt ("sequence discrepancy"). `Conn.CloseReason()` then returns `srt.ErrSequenceDiscrepancy`.

The receive buffer must hold the packets of the latency and the round-trip time (RTT):

```
packets ≈ bitrate / 8 × (latency + RTT) / payload size
```

For example, a stream of 20 Mbit/s with a latency of 500 ms over a link with an RTT of 100 ms needs about 20,000,000 / 8 × 0.6 s / 1316 bytes ≈ 1140 packets, which the default covers. A stream of 50 Mbit/s with a latency of 2 s needs about 9970 packets, more than the default:

```go
import (
    "time"

    "github.com/datarhei/gosrt"
)

config := srt.DefaultConfig()
config.Latency = 2 * time.Second

// Room for 12000 packets of 1472 bytes (MSS of 1500 bytes minus 28 bytes for the IP and UDP headers)
config.ReceiverBufferSize = 12000 * 1472
```

The same in an SRT URL: `srt://127.0.0.1:6000?latency=2000&rcvbuf=17664000`.

A receive buffer that is too small shows in the statistics of the connection:

- `Accumulated.PktRecvBufferFull` counts the packets that didn't fit into the receive buffer. They are also counted in `Accumulated.PktRecvDrop`.
- On the sender, `Accumulated.PktSendDropUnsent` counts the packets that were dropped because they were too late without having been sent, because the receiver had no room for them. They are also counted in `Accumulated.PktSendDrop`.
- `Instantaneous.PktRecvBuf` is the number of packets in the receive buffer, `Instantaneous.PktRecvBufSize` its capacity, and `Instantaneous.ByteAvailRecvBuf` the available space in bytes (available packets times the MSS, as in libsrt).

The first packet that doesn't fit is also logged on the topic `data:recv:bufferfull`, later ones at most every 10 seconds (see [Logging](#logging)).

## UDP socket buffers

Before packets reach the receive buffer, they wait in the receive buffer of the UDP socket, in the kernel. If it overflows, e.g. with a burst of packets while the application is busy, the kernel drops packets. They show up as losses and retransmissions (`PktRecvLoss`, `PktRecvRetrans`), although the network didn't lose them. On Linux, `netstat -su` counts them as "receive buffer errors".

- **`UDPReceiveBufferSize`** (`udp_rcvbuf` in an SRT URL) sets the size of the socket's receive buffer in bytes, at least the MSS. By default, it's the size of the receive buffer in packets times the MSS, as in libsrt: 8192 × 1500 = 12,288,000 bytes.
- **`UDPSendBufferSize`** (`udp_sndbuf`) sets the size of the socket's send buffer in bytes, at least the MSS. By default, the OS default is kept. libsrt sets 65536 bytes, which would reduce the default on e.g. Linux.

A buffer is only enlarged, never reduced. The OS may cap the size: Linux at `net.core.rmem_max` and `net.core.wmem_max` (often only 208 KiB), macOS at `kern.ipc.maxsockbuf`. The size that has been set is logged on the topic `listen` or `dial`, e.g.:

```
UDP receive buffer: requested 12288000 bytes, was 212992 bytes, is 425984 bytes (capped by the OS, see net.core.rmem_max and net.core.wmem_max)
```

Linux reports twice the size that has been set, because it accounts for its overhead. To allow the default receive buffer on Linux:

```
sysctl -w net.core.rmem_max=12288000
```

All connections of a listener share its socket. The size of the socket's buffers is therefore taken from the config of the listener (`Listen`), not from the config of a single connection (`ConnRequest.Accept`).

After the socket, packets pass through queues in gosrt until a connection handles them: the receive queue of the listener or dialer (2048 packets), and the network queue of each connection (1024 packets). If the application doesn't keep up with receiving, e.g. because the handling of the packets is held up, a full queue drops packets as well. They are counted per connection in `Accumulated.PktRecvQueueFull` of the statistics, and logged on the topics `listen`, `dial`, and `connection:error`, the first one right away and later ones at most every 10 seconds. Packets the kernel drops only show in its statistics (`netstat -su`).

## Logging

This SRT module has a built-in logging facility for debugging purposes. Check the `Logger` interface and the `NewLogger(topics []string)` function. Because logging everything would be too much output if you wonly want to debug something specific, you have the possibility to limit the logging to specific areas like everything regarding a connection or only the handshake. That's why there are various topics.

In the contributed server you see an example of how logging is used. Here's the essence:

```go
logger := srt.NewLogger([]string{"connection", "handshake"})

config := srt.DefaultConfig
config.Logger = logger

ln, err := srt.Listen("udp", ":6000", config)
if err != nil {
    // handle error
}

go func() {
    for m := range logger.Listen() {
        fmt.Fprintf(os.Stderr, "%#08x %s (in %s:%d)\n%s \n", m.SocketId, m.Topic, m.File, m.Line, m.Message)
    }
}()

for {
    conn, mode, err := ln.Accept(acceptFn)
    ...
}
```

Currently known topics are:

```
connection:close
connection:error
connection:filter
connection:new
connection:recv:ctrl:user
connection:rtt
connection:tsbpd
control:recv:ACK:cif
control:recv:ACK:dump
control:recv:ACK:error
control:recv:ACKACK:dump
control:recv:ACKACK:error
control:recv:DROPREQ:cif
control:recv:DROPREQ:dump
control:recv:DROPREQ:error
control:recv:HSReq:cif
control:recv:HSReq:dump
control:recv:HSReq:error
control:recv:HSRes:cif
control:recv:HSRes:dump
control:recv:HSRes:error
control:recv:keepalive:dump
control:recv:KMReq:cif
control:recv:KMReq:dump
control:recv:KMReq:error
control:recv:KMRes:cif
control:recv:KMRes:dump
control:recv:KMRes:error
control:recv:NAK:cif
control:recv:NAK:dump
control:recv:NAK:error
control:recv:shutdown:dump
control:send:ACK:cif
control:send:ACK:dump
control:send:ACKACK:dump
control:send:DROPREQ:cif
control:send:DROPREQ:dump
control:send:DROPREQ:error
control:send:HSReq:cif
control:send:HSReq:dump
control:send:keepalive:dump
control:send:KMReq:cif
control:send:KMReq:dump
control:send:KMReq:error
control:send:NAK:cif
control:send:NAK:dump
control:send:shutdown:cif
control:send:shutdown:dump
data:recv:bufferfull
data:recv:dump
data:recv:undecrypted
data:send:dump
dial
fec:send:dump
handshake:recv:cif
handshake:recv:dump
handshake:recv:error
handshake:recv:filter
handshake:send:cif
handshake:send:dump
listen
packet:recv:dump
packet:recv:error
packet:send:dump
packet:send:error
pubsub:close
pubsub:error
pubsub:new
pubsub:publish
pubsub:subscribe
```

You can run `make logtopics` in order to extract the list of topics.

## Docker

The docker image you can build with `docker build -t srt .` provides the example SRT client and server as mentioned in the paragraph above.
E.g. run the server with `docker run -it --rm -p 6001:6001/udp srt srt-server -addr :6001`.
