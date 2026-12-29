package srt

import (
	"fmt"
	"math"
	"net"
	"time"

	"github.com/datarhei/gosrt/crypto"
	"github.com/datarhei/gosrt/fec"
	"github.com/datarhei/gosrt/packet"
	"github.com/datarhei/gosrt/rand"
)

// ConnRequest is an incoming connection request
type ConnRequest interface {
	// RemoteAddr returns the address of the peer. The returned net.Addr
	// is a copy and can be used at will.
	RemoteAddr() net.Addr

	// Version returns the handshake version of the incoming request. Currently
	// known versions are 4 and 5. With version 4 the StreamId will always be
	// empty and IsEncrypted will always return false. An incoming version 4
	// connection will always be publishing.
	Version() uint32

	// StreamId returns the streamid of the requesting connection. Use this
	// to decide what to do with the connection.
	StreamId() string

	// SocketId return the socketid of the connection.
	SocketId() uint32

	// PeerSocketId returns the socketid of the peer of the connection.
	PeerSocketId() uint32

	// IsEncrypted returns whether the connection is encrypted. If it is
	// encrypted, use SetPassphrase to set the passphrase for decrypting.
	IsEncrypted() bool

	// SetPassphrase sets the passphrase in order to decrypt the incoming
	// data. Returns an error if the passphrase did not work or the connection
	// is not encrypted.
	SetPassphrase(p string) error

	// SetRejectionReason sets the rejection reason for the connection. If
	// no set, REJ_PEER will be used.
	//
	// Deprecated: replaced by Reject().
	SetRejectionReason(r RejectionReason)

	// SetReceiverLatency overrides the listener's ReceiverLatency for this
	// connection. Call it before Accept(). The value is clamped to 0-65535ms.
	SetReceiverLatency(latency time.Duration)

	// SetPeerLatency overrides the listener's PeerLatency for this
	// connection. Call it before Accept(). The value is clamped to 0-65535ms.
	SetPeerLatency(latency time.Duration)

	// Accept accepts the request and returns a connection.
	Accept() (Conn, error)

	// Reject rejects the request.
	Reject(r RejectionReason)
}

// maxTsbpdDelay is the largest latency the handshake can carry (16-bit ms).
const maxTsbpdDelay = math.MaxUint16 * time.Millisecond

// connRequest implements the ConnRequest interface
type connRequest struct {
	ln              *listener
	addr            net.Addr
	localAddr       net.Addr
	start           time.Time
	socketId        uint32
	peerSocketId    uint32
	timestamp       uint32
	config          Config
	handshake       *packet.CIFHandshake
	crypto          crypto.Crypto
	passphrase      string
	passphraseWrong bool // SetPassphrase has been called with a passphrase that doesn't decrypt the caller's key
	rejectionReason RejectionReason

	// The size of the receive buffer in packets. As in libsrt, it's derived from the configured MSS, before the
	// MSS is negotiated, such that it matches the flow window that is announced in the handshake.
	recvBufferPackets uint32
}

func cloneCIFHandshake(cif *packet.CIFHandshake) *packet.CIFHandshake {
	if cif == nil {
		return nil
	}

	clone := *cif

	if cif.SRTHS != nil {
		srths := *cif.SRTHS
		clone.SRTHS = &srths
	}

	if cif.SRTKM != nil {
		srtkm := *cif.SRTKM
		clone.SRTKM = &srtkm
	}

	return &clone
}

func (ln *listener) sendHandshakeResponse(addr net.Addr, localAddr net.Addr, started time.Time, peerSocketId uint32, cif *packet.CIFHandshake) {
	if cif == nil {
		return
	}

	p := packet.NewPacket(addr)
	p.Header().IsControlPacket = true
	p.Header().ControlType = packet.CTRLTYPE_HANDSHAKE
	p.Header().SubType = 0
	p.Header().TypeSpecific = 0
	p.Header().Timestamp = uint32(time.Since(started).Microseconds())
	p.Header().DestinationSocketId = peerSocketId
	p.Header().LocalAddr = localAddr
	p.MarshalCIF(cloneCIFHandshake(cif))
	ln.log("handshake:send:dump", func() string { return p.Dump() })
	ln.log("handshake:send:cif", func() string { return cif.String() })
	ln.send(p)
}

// rejectHandshake sends the handshake back to the caller as a rejection with the reason. The caller logs why, if
// the reason is an error.
func (ln *listener) rejectHandshake(p packet.Packet, cif *packet.CIFHandshake, reason RejectionReason) {
	cif.HandshakeType = packet.HandshakeType(reason)
	p.MarshalCIF(cif)

	ln.log("handshake:send:dump", func() string { return p.Dump() })
	ln.log("handshake:send:cif", func() string { return cif.String() })

	ln.send(p)
}

func newConnRequest(ln *listener, p packet.Packet) *connRequest {
	cif := &packet.CIFHandshake{}

	err := p.UnmarshalCIF(cif)

	ln.log("handshake:recv:dump", func() string { return p.Dump() })
	ln.log("handshake:recv:cif", func() string { return cif.String() })

	if err != nil {
		ln.log("handshake:recv:error", func() string { return err.Error() })
		return nil
	}

	// Assemble the response (4.3.1.  Caller-Listener Handshake)

	p.Header().ControlType = packet.CTRLTYPE_HANDSHAKE
	p.Header().SubType = 0
	p.Header().TypeSpecific = 0
	p.Header().Timestamp = uint32(time.Since(ln.start).Microseconds())
	p.Header().DestinationSocketId = cif.SRTSocketId

	cif.PeerIP.FromNetAddr(ln.addr)

	// Create a copy of the configuration for the connection
	config := ln.config
	recvBufferPackets := config.receiveBufferPackets()

	if cif.HandshakeType == packet.HSTYPE_INDUCTION {
		// cif
		cif.Version = 5
		cif.EncryptionField = 0 // Don't advertise any specific encryption method
		cif.ExtensionField = 0x4A17
		//cif.initialPacketSequenceNumber = newCircular(0, MAX_SEQUENCENUMBER)
		//cif.maxTransmissionUnitSize = 0
		//cif.maxFlowWindowSize = 0
		//cif.SRTSocketId = 0
		cif.SynCookie = ln.syncookie.Get(p.Header().Addr.String())

		p.MarshalCIF(cif)

		ln.log("handshake:send:dump", func() string { return p.Dump() })
		ln.log("handshake:send:cif", func() string { return cif.String() })

		ln.send(p)
	} else if cif.HandshakeType == packet.HSTYPE_CONCLUSION {
		// Verify the SYN cookie
		if !ln.syncookie.Verify(cif.SynCookie, p.Header().Addr.String()) {
			ln.log("handshake:recv:error", func() string { return "invalid SYN cookie" })
			ln.rejectHandshake(p, cif, REJ_ROGUE)

			return nil
		}

		// Peer is advertising a too big MSS
		if cif.MaxTransmissionUnitSize > MAX_MSS_SIZE {
			ln.log("handshake:recv:error", func() string { return fmt.Sprintf("MTU is too big (%d bytes)", cif.MaxTransmissionUnitSize) })
			ln.rejectHandshake(p, cif, REJ_ROGUE)

			return nil
		}

		// Peer is advertising a too small MSS, the minimal payload doesn't fit. The minimal MSS depends on the
		// address family, as in libsrt. This is checked before the MSS is used, because the sizes derived from it
		// are unsigned and would wrap around.
		if min(cif.MaxTransmissionUnitSize, config.MSS) < minMSSSize(p.Header().Addr) {
			ln.log("handshake:recv:error", func() string {
				return fmt.Sprintf("MTU is too small (%d bytes) to fit the minimal payload size (%d bytes)", min(cif.MaxTransmissionUnitSize, config.MSS), MIN_PAYLOAD_SIZE)
			})
			ln.rejectHandshake(p, cif, REJ_ROGUE)

			return nil
		}

		// If the peer has a smaller MTU size, adjust to it
		config.MSS = min(config.MSS, cif.MaxTransmissionUnitSize)

		// As in libsrt, the configured payload size is kept, unless it doesn't fit into the MSS with the headers of
		// the peer's address family, e.g. 1436 bytes for IPv6 with an MSS of 1500 bytes (libsrt's CUDT::setupCC)
		if maxPayload := maxPayloadSize(config.MSS, p.Header().Addr); config.PayloadSize > maxPayload {
			ln.log("listen", func() string {
				return fmt.Sprintf("the payload size is reduced from %d to %d bytes to fit into the MSS of %d bytes", config.PayloadSize, maxPayload, config.MSS)
			})
			config.PayloadSize = maxPayload
		}

		// We only support HSv4 and HSv5
		if cif.Version == 4 {
			// Check if the type (encryption field + extension field) has the value 2
			if cif.EncryptionField != 0 || cif.ExtensionField != 2 {
				ln.log("handshake:recv:error", func() string { return "invalid type, expecting a value of 2 (UDT_DGRAM)" })
				ln.rejectHandshake(p, cif, REJ_ROGUE)

				return nil
			}
		} else if cif.Version == 5 {
			if cif.SRTHS == nil {
				ln.log("handshake:recv:error", func() string { return "missing handshake extension" })
				ln.rejectHandshake(p, cif, REJ_ROGUE)

				return nil
			}

			// Check if the peer version is sufficient
			if cif.SRTHS.SRTVersion < config.MinVersion {
				ln.log("handshake:recv:error", func() string {
					return fmt.Sprintf("peer version insufficient (%#06x), expecting at least %#06x", cif.SRTHS.SRTVersion, config.MinVersion)
				})
				ln.rejectHandshake(p, cif, REJ_VERSION)

				return nil
			}

			// Check the required SRT flags
			if !cif.SRTHS.SRTFlags.TSBPDSND || !cif.SRTHS.SRTFlags.TSBPDRCV || !cif.SRTHS.SRTFlags.TLPKTDROP || !cif.SRTHS.SRTFlags.PERIODICNAK || !cif.SRTHS.SRTFlags.REXMITFLG {
				ln.log("handshake:recv:error", func() string { return "not all required flags are set" })
				ln.rejectHandshake(p, cif, REJ_ROGUE)

				return nil
			}

			// We only support live streaming
			if cif.SRTHS.SRTFlags.STREAM {
				ln.log("handshake:recv:error", func() string { return "only live streaming is supported" })
				ln.rejectHandshake(p, cif, REJ_MESSAGEAPI)

				return nil
			}

			// We only support live congestion control
			if cif.HasCongestionCtl && cif.CongestionCtl != "live" {
				ln.log("handshake:recv:error", func() string { return "only live congestion control is supported" })
				ln.rejectHandshake(p, cif, REJ_CONGESTION)

				return nil
			}

			// We don't support groups (connection bonding). Reject the request, as a libsrt built with bonding does
			// without SRTO_GROUPCONNECT. A caller in a group drops the connection if the response has no group.
			if cif.HasGroup {
				ln.log("handshake:recv:error", func() string { return "groups (connection bonding) are not supported" })
				ln.rejectHandshake(p, cif, REJ_GROUP)

				return nil
			}

			// Negotiate the packet filter.
			peerFilter := ""
			if cif.HasFilter {
				peerFilter = cif.PacketFilter
			}

			filter, err := fec.Negotiate(config.PacketFilter, peerFilter)
			if err != nil {
				ln.log("handshake:recv:error", func() string {
					return fmt.Sprintf("incompatible packet filter (local %q, peer %q): %s", config.PacketFilter, peerFilter, err)
				})
				ln.rejectHandshake(p, cif, REJ_FILTER)

				return nil
			}

			if len(peerFilter) != 0 && len(filter) == 0 {
				ln.log("handshake:recv:filter", func() string {
					return fmt.Sprintf("peer requested packet filter %q, but none is configured. Continuing without packet filter", peerFilter)
				})
			}

			config.PacketFilter = filter
		} else {
			ln.log("handshake:recv:error", func() string { return fmt.Sprintf("only HSv4 and HSv5 are supported (got HSv%d)", cif.Version) })
			ln.rejectHandshake(p, cif, REJ_ROGUE)

			return nil
		}

		req := &connRequest{
			ln:           ln,
			addr:         p.Header().Addr,
			localAddr:    p.Header().LocalAddr,
			start:        time.Now(),
			peerSocketId: cif.SRTSocketId,
			timestamp:    p.Header().Timestamp,
			config:       config,
			handshake:    cif,

			recvBufferPackets: recvBufferPackets,
		}

		if cif.SRTKM != nil {
			cr, err := crypto.New(int(cif.SRTKM.KLen))
			if err != nil {
				ln.log("handshake:recv:error", func() string { return fmt.Sprintf("crypto: %s", err) })
				ln.rejectHandshake(p, cif, REJ_ROGUE)

				return nil
			}

			req.crypto = cr
		}

		ln.lock.Lock()

		// We received a duplicate request from the same peer (same remote address and same peer socket ID):
		// resend the conclusion response if the connection has already been accepted, otherwise ignore it.
		existingConn, exists := ln.connsByPeer[newPeerKey(p.Header().Addr, cif.SRTSocketId)]
		if exists {
			ln.lock.Unlock()

			if existingConn != nil {
				ln.sendHandshakeResponse(p.Header().Addr, p.Header().LocalAddr, existingConn.start, cif.SRTSocketId, existingConn.handshakeResp)
			}

			return nil
		}

		// Already fill connsByPeer for this connection
		ln.connsByPeer[newPeerKey(p.Header().Addr, cif.SRTSocketId)] = nil

		// Already reserve a socketId for this connection
		socketId, err := req.generateSocketId()
		if err == nil {
			ln.conns[socketId] = nil
			req.socketId = socketId
		}

		ln.lock.Unlock()

		// We couldn't create a socketId: reject silently
		if err != nil {
			return nil
		}

		return req
	} else {
		if cif.HandshakeType.IsRejection() {
			ln.log("handshake:recv:error", func() string { return fmt.Sprintf("connection rejected: %s", cif.HandshakeType.String()) })
		} else {
			ln.log("handshake:recv:error", func() string { return fmt.Sprintf("unsupported handshake: %s", cif.HandshakeType.String()) })
		}
	}

	return nil
}

func (req *connRequest) RemoteAddr() net.Addr {
	addr, _ := net.ResolveUDPAddr("udp", req.addr.String())
	return addr
}

func (req *connRequest) Version() uint32 {
	return req.handshake.Version
}

func (req *connRequest) StreamId() string {
	return req.handshake.StreamId
}

func (req *connRequest) SocketId() uint32 {
	return req.socketId
}

func (req *connRequest) PeerSocketId() uint32 {
	return req.peerSocketId
}

func (req *connRequest) IsEncrypted() bool {
	return req.crypto != nil
}

func (req *connRequest) SetPassphrase(passphrase string) error {
	if req.handshake.Version == 5 {
		if req.crypto == nil {
			return fmt.Errorf("listen: request without encryption")
		}

		if err := req.crypto.UnmarshalKM(req.handshake.SRTKM, passphrase); err != nil {
			req.passphraseWrong = true
			return err
		}
	}

	req.passphrase = passphrase

	return nil
}

func (req *connRequest) SetRejectionReason(reason RejectionReason) {
	req.rejectionReason = reason
}

func (req *connRequest) SetReceiverLatency(latency time.Duration) {
	req.config.ReceiverLatency = min(max(latency, 0), maxTsbpdDelay)
}

func (req *connRequest) SetPeerLatency(latency time.Duration) {
	req.config.PeerLatency = min(max(latency, 0), maxTsbpdDelay)
}

func (req *connRequest) Reject(reason RejectionReason) {
	req.ln.lock.Lock()
	defer req.ln.lock.Unlock()

	if cr, hasReq := req.ln.connsByPeer[newPeerKey(req.addr, req.peerSocketId)]; !hasReq || cr != nil {
		return
	}

	p := packet.NewPacket(req.addr)
	p.Header().IsControlPacket = true
	p.Header().ControlType = packet.CTRLTYPE_HANDSHAKE
	p.Header().SubType = 0
	p.Header().TypeSpecific = 0
	p.Header().Timestamp = uint32(time.Since(req.ln.start).Microseconds())
	p.Header().DestinationSocketId = req.peerSocketId
	p.Header().LocalAddr = req.localAddr

	req.ln.rejectHandshake(p, req.handshake, reason)

	delete(req.ln.conns, req.socketId)
	delete(req.ln.connsByPeer, newPeerKey(req.addr, req.peerSocketId))
}

// generateSocketId generates an SRT SocketID that can be used for this connection
func (req *connRequest) generateSocketId() (uint32, error) {
	for range 10 {
		socketId, err := rand.Uint32()
		if err != nil {
			return 0, fmt.Errorf("could not generate random socket id")
		}

		// check that the socket id is not already in use
		if _, found := req.ln.conns[socketId]; !found {
			return socketId, nil
		}
	}

	return 0, fmt.Errorf("could not generate unused socketid")
}

func (req *connRequest) Accept() (Conn, error) {
	// The caller encrypts, but there's no passphrase for its key, as libsrt: with EnforcedEncryption the request is
	// rejected. Without it, the connection is established anyway. It has no key, so the caller's packets are
	// dropped, and the response tells the caller why.
	connCrypto := req.crypto
	kmError := uint32(0)

	if req.crypto != nil && len(req.passphrase) == 0 {
		reason, err := REJ_UNSECURE, fmt.Errorf("%w: passphrase is missing", ErrKeyMaterial)
		kmError = packet.KM_NOSECRET
		if req.passphraseWrong {
			reason, err = REJ_BADSECRET, fmt.Errorf("%w: passphrase is wrong", ErrKeyMaterial)
			kmError = packet.KM_BADSECRET
		}

		if req.config.EnforcedEncryption {
			req.Reject(reason)
			return nil, err
		}

		connCrypto = nil
	}

	req.ln.lock.Lock()
	defer req.ln.lock.Unlock()

	if cr, hasReq := req.ln.connsByPeer[newPeerKey(req.addr, req.peerSocketId)]; !hasReq || cr != nil {
		return nil, fmt.Errorf("connection already accepted")
	}

	// Select the largest TSBPD delay advertised by the caller, but at least the configured latency
	recvTsbpdDelay := uint16(req.config.ReceiverLatency.Milliseconds())
	sendTsbpdDelay := uint16(req.config.PeerLatency.Milliseconds())

	if req.handshake.Version == 5 {
		if req.handshake.SRTHS.SendTSBPDDelay > recvTsbpdDelay {
			recvTsbpdDelay = req.handshake.SRTHS.SendTSBPDDelay
		}

		if req.handshake.SRTHS.RecvTSBPDDelay > sendTsbpdDelay {
			sendTsbpdDelay = req.handshake.SRTHS.RecvTSBPDDelay
		}

		req.config.StreamId = req.handshake.StreamId
	}

	req.config.Passphrase = req.passphrase

	localAddr := req.localAddr
	if localAddr == nil {
		localAddr = req.ln.addr
	}

	// Create a new connection
	conn := newSRTConn(srtConnConfig{
		version:                     req.handshake.Version,
		localAddr:                   localAddr,
		remoteAddr:                  req.addr,
		config:                      req.config,
		start:                       req.start,
		socketId:                    req.socketId,
		peerSocketId:                req.peerSocketId,
		tsbpdTimeBase:               uint64(req.timestamp),
		tsbpdDelay:                  uint64(recvTsbpdDelay) * 1000,
		peerTsbpdDelay:              uint64(sendTsbpdDelay) * 1000,
		peerFlowWindow:              req.handshake.MaxFlowWindowSize, // the caller's, the response gets ours below
		recvBufferPackets:           req.recvBufferPackets,
		initialPacketSequenceNumber: req.handshake.InitialPacketSequenceNumber,
		crypto:                      connCrypto,
		keyBaseEncryption:           packet.EvenKeyEncrypted,
		onSend:                      req.ln.send,
		onShutdown:                  req.ln.handleShutdown,
		logger:                      req.config.Logger,
	})

	req.ln.log("connection:new", func() string { return fmt.Sprintf("%#08x (%s)", conn.SocketId(), conn.StreamId()) })

	req.handshake.SRTSocketId = req.socketId
	req.handshake.SynCookie = 0

	// Tell the caller that its key can't be used
	if kmError != 0 {
		req.handshake.HasKM = true
		req.handshake.SRTKM = &packet.CIFKeyMaterialExtension{Error: kmError}
	}

	// Announce our own flow window, not the one of the caller
	req.handshake.MaxFlowWindowSize = min(req.recvBufferPackets, req.config.FC)

	// Announce the negotiated MSS, the smaller one of ours and the caller's, as libsrt does. The caller takes it
	// over, otherwise it would send packets that are too large for us.
	req.handshake.MaxTransmissionUnitSize = req.config.MSS

	if req.handshake.Version == 5 {
		//  3.2.1.1.1.  Handshake Extension Message Flags
		req.handshake.SRTHS.SRTVersion = SRT_VERSION
		req.handshake.SRTHS.SRTFlags.TSBPDSND = true
		req.handshake.SRTHS.SRTFlags.TSBPDRCV = true
		req.handshake.SRTHS.SRTFlags.CRYPT = true
		req.handshake.SRTHS.SRTFlags.TLPKTDROP = true
		req.handshake.SRTHS.SRTFlags.PERIODICNAK = true
		req.handshake.SRTHS.SRTFlags.REXMITFLG = true
		req.handshake.SRTHS.SRTFlags.STREAM = false
		// The handshake is the one received from the peer. Don't echo the peer's filter
		// back, respond with the negotiated one.
		req.handshake.SRTHS.SRTFlags.PACKET_FILTER = len(req.config.PacketFilter) > 0
		req.handshake.HasFilter = len(req.config.PacketFilter) > 0
		req.handshake.PacketFilter = req.config.PacketFilter
		req.handshake.SRTHS.RecvTSBPDDelay = recvTsbpdDelay
		req.handshake.SRTHS.SendTSBPDDelay = sendTsbpdDelay
	}

	conn.handshakeResp = cloneCIFHandshake(req.handshake)

	req.ln.sendHandshakeResponse(req.addr, req.localAddr, req.start, req.peerSocketId, conn.handshakeResp)

	req.ln.conns[req.socketId] = conn
	req.ln.connsByPeer[newPeerKey(req.addr, req.peerSocketId)] = conn

	return conn, nil
}
