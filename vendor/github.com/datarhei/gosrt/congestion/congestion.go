// Package congestions provides interfaces and types congestion control implementations for SRT
package congestion

import (
	"github.com/datarhei/gosrt/circular"
	"github.com/datarhei/gosrt/packet"
)

// DefaultBufferPackets is the size of the receive buffer in packets if none is given, as libsrt's DEF_BUFFER_SIZE.
const DefaultBufferPackets = 8192

// Sender is the sending part of the congestion control
type Sender interface {
	// Stats returns sender statistics.
	Stats() SendStats

	// Flush flushes all queued packages.
	Flush()

	// Push pushes a packet to be send on the sender queue.
	Push(p packet.Packet)

	// Tick gets called from a connection in order to proceed with the queued packets. The provided value for
	// now is corresponds to the timestamps in the queued packets. Those timestamps are the microseconds
	// since the start of the connection.
	Tick(now uint64)

	// ACK gets called when a sequence number has been confirmed from a receiver.
	ACK(sequenceNumber circular.Number)

	// NAK get called when packets with the listed sequence number should be resend.
	NAK(sequenceNumbers []circular.Number)

	// SetDropThreshold sets the threshold in microseconds for when to drop too late packages from the queue.
	SetDropThreshold(threshold uint64)
}

// Receiver is the receiving part of the congestion control
type Receiver interface {
	// Stats returns receiver statistics.
	Stats() ReceiveStats

	// PacketRate returns the current packets and bytes per second, and the capacity of the link.
	PacketRate() (pps, bps, capacity float64)

	// Flush flushes all queued packages.
	Flush()

	// Push pushes a recieved packet to the receiver queue.
	Push(pkt packet.Packet)

	// Tick gets called from a connection in order to proceed with queued packets. The provided value for
	// now is corresponds to the timestamps in the queued packets. Those timestamps are the microseconds
	// since the start of the connection.
	Tick(now uint64)

	// SetNAKInterval sets the interval between two periodic NAK messages to the sender in microseconds.
	SetNAKInterval(nakInterval uint64)

	// SetRTT sets the smoothed round-trip time in microseconds.
	SetRTT(rtt uint64)
}

// ReceiverDropper is optionally implemented by receivers that handle sender
// drop requests. Existing Receiver implementations do not need to implement it.
type ReceiverDropper interface {
	// Drop marks an inclusive sequence range as no longer available from the sender.
	// Already received packets retain their scheduled delivery time.
	Drop(first, last circular.Number)
}

// SenderFlowWindow is optionally implemented by senders that respect the flow window of the receiver. Existing
// Sender implementations do not need to implement it.
type SenderFlowWindow interface {
	// FlowWindow sets the number of packets the receiver has room for, as reported in a full or small ACK
	// with the given sequence number. ACK has been called with the same sequence number before.
	FlowWindow(sequenceNumber circular.Number, packets uint32)
}

// ReceiverBuffer is optionally implemented by receivers with a bounded receive buffer. Existing Receiver
// implementations do not need to implement it.
type ReceiverBuffer interface {
	// AvailableBuffer returns the number of packets the receive buffer has room for. It's reported to the
	// sender in every full ACK.
	AvailableBuffer() uint32
}

// ReceiverPacketDropper is optionally implemented by receivers that can hold the place of a
// received packet that has to be dropped. Existing Receiver implementations do not need to implement it.
type ReceiverPacketDropper interface {
	// PushDropped pushes a received packet to the receiver queue that has to be dropped, e.g. because
	// it could not be decrypted. It will not be reported as missing and it will not be delivered.
	PushDropped(pkt packet.Packet)
}

// SendStats are collected statistics from a sender
type SendStats struct {
	Pkt  uint64 // Sent packets in total
	Byte uint64 // Sent bytes in total

	PktUnique  uint64
	ByteUnique uint64

	// The total number of DATA packets that the receiver reported as lost (NAK), as in libsrt. Packets that the
	// sender drops because they're too late are counted in PktDrop only.
	PktLoss  uint64
	ByteLoss uint64

	PktRetrans  uint64
	ByteRetrans uint64

	UsSndDuration uint64 // microseconds

	// The total number of DATA packets that the sender dropped because they're too late, as in libsrt
	PktDrop  uint64
	ByteDrop uint64

	// The total number of DATA packets that the sender dropped because they're too late, without having sent them,
	// because the flow window held them back: the receiver had no room for them. They are included in PktDrop.
	PktDropUnsent  uint64
	ByteDropUnsent uint64

	// instantaneous
	PktBuf  uint64
	ByteBuf uint64
	MsBuf   uint64

	PktFlightSize uint64 // The number of packets that have been sent, but not acknowledged yet
	PktFlowWindow uint64 // The number of packets the receiver has room for, 0 if unlimited

	UsPktSndPeriod float64 // microseconds
	BytePayload    uint64

	MbpsEstimatedInputBandwidth float64
	MbpsEstimatedSentBandwidth  float64

	PktLossRate float64
}

// ReceiveStats are collected statistics from a reciever
type ReceiveStats struct {
	// The total number of received DATA packets, including retransmitted packets.
	Pkt  uint64
	Byte uint64

	// The total number of unique original, retransmitted or recovered by the packet filter DATA packets, received in time.
	PktUnique  uint64
	ByteUnique uint64

	// The total number of SRT DATA packets detected as presently missing (either reordered or lost).
	PktLoss  uint64
	ByteLoss uint64

	// The total number of SRT DATA packets that were actually lost, i.e. not delivered.
	PktLost uint64

	// The total number of retransmitted packets registered at the receiver side.
	PktRetrans  uint64
	ByteRetrans uint64

	// The number of packets received but ignored due to having arrived too late.
	PktBelated  uint64
	ByteBelated uint64

	// The total number of packets that arrived out of order, but still in time.
	PktLate  uint64
	ByteLate uint64

	// The total number of DATA packets that haven't been delivered to the upstream application, as in libsrt: packets that
	// have been skipped because they didn't arrive in time or the sender dropped them (also counted in PktLost), packets
	// that couldn't be decrypted, and packets that didn't fit into the receive buffer (PktBufferFull). Packets that
	// arrived too late (PktBelated) or more than once (PktDuplicate) are not included. The bytes of skipped packets are
	// estimated from the average payload size.
	PktDrop  uint64
	ByteDrop uint64

	// The total number of DATA packets that arrived while they already were in the receive buffer, e.g. because they
	// have been retransmitted unnecessarily.
	PktDuplicate  uint64
	ByteDuplicate uint64

	// The total number of DATA packets that have been dropped because they didn't fit into the receive buffer. They are included in PktDrop.
	PktBufferFull uint64

	// The capacity of the receive buffer in packets, and how many of them are available. As in libsrt, the packets that
	// have been acknowledged, but not yet delivered, aren't available.
	PktBufSize  uint64
	PktAvailBuf uint64

	// instantaneous
	PktBuf  uint64
	ByteBuf uint64
	MsBuf   uint64

	// The max. distance in sequence numbers of an original (not retransmitted) packet that arrived out of order.
	PktReorderDistance uint64

	// The current reorder tolerance in packets. It adapts to the reordering on the link, up to LossMaxTTL.
	PktReorderTolerance uint64

	// The moving average of how late belated packets are, in microseconds: the time between their time to play and
	// their arrival, as in libsrt.
	UsAvgBelatedTime float64

	BytePayload uint64

	MbpsEstimatedRecvBandwidth float64
	MbpsEstimatedLinkCapacity  float64

	PktLossRate float64
}
