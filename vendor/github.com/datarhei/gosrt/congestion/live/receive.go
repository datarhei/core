package live

import (
	"container/list"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/datarhei/gosrt/circular"
	"github.com/datarhei/gosrt/congestion"
	"github.com/datarhei/gosrt/packet"
)

// ReceiveConfig is the configuration for the liveRecv congestion control
type ReceiveConfig struct {
	InitialSequenceNumber circular.Number
	PeriodicACKInterval   uint64 // microseconds
	PeriodicNAKInterval   uint64 // microseconds
	ReorderTolerance      uint32 // packets, max. reorder tolerance (SRTO_LOSSMAXTTL)
	MinReorderTolerance   uint32 // packets, the tolerance doesn't decay below this value; <= ReorderTolerance
	BufferPackets         uint32 // packets, size of the receive buffer (SRTO_RCVBUF); zero uses libsrt's default
	OnSendACK             func(seq circular.Number, light bool)
	OnSendNAK             func(list []circular.Number)
	OnDeliver             func(p packet.Packet)

	// OnSequenceDiscrepancy is called with the sequence number of a packet that is past the end of the
	// empty receive buffer. As in libsrt, receiving can't continue and the connection should be closed.
	// It's called with the receiver's lock held and must not call back into the receiver.
	OnSequenceDiscrepancy func(seq circular.Number)

	// OnBufferFull is called with the sequence number of every packet that doesn't fit into the receive
	// buffer and is dropped. It's called with the receiver's lock held and must not call back into the
	// receiver.
	OnBufferFull func(seq circular.Number)

	// Now returns the current time in microseconds, on the same time base as the PktTsbpdTime of the packets and
	// the time that is passed to Tick. It's used for the statistics of belated packets. If nil, the time of the
	// last Tick is used.
	Now func() uint64
}

// receiver implements the Receiver interface
type receiver struct {
	maxSeenSequenceNumber       circular.Number
	lastACKSequenceNumber       circular.Number
	lastDeliveredSequenceNumber circular.Number
	packetList                  *list.List
	dropped                     map[uint32]struct{} // sequence numbers of packets in packetList that are dropped
	dropRanges                  []dropRange
	bufferPackets               uint32 // packets
	lock                        sync.RWMutex

	nPackets uint

	periodicACKInterval uint64 // config
	periodicNAKInterval uint64 // config
	maxReorderTolerance uint32 // config, packets
	minReorderTolerance uint32 // config, packets
	rtt                 uint64 // microseconds, smoothed round-trip time

	reorderTolerance uint32 // packets, current reorder tolerance
	freshLoss        []freshLoss
	consecOrdered    int
	consecEarly      int

	lastPeriodicACK uint64
	lastPeriodicNAK uint64

	lastTick       uint64        // microseconds, the time of the last Tick
	now            func() uint64 // see ReceiveConfig.Now
	avgBelatedTime float64       // microseconds, the moving average of how late belated packets are

	avgPayloadSize  float64 // bytes
	avgLinkCapacity float64 // packets per second

	probeTime    time.Time
	probeNextSeq circular.Number

	statistics congestion.ReceiveStats

	rate struct {
		last   uint64 // microseconds
		period uint64

		packets      uint64
		bytes        uint64
		bytesRetrans uint64

		packetsPerSecond float64
		bytesPerSecond   float64

		pktLossRate float64
	}

	sendACK               func(seq circular.Number, light bool)
	sendNAK               func(list []circular.Number)
	deliver               func(p packet.Packet)
	onSequenceDiscrepancy func(seq circular.Number)
	onBufferFull          func(seq circular.Number)
}

// NewReceiver takes a ReceiveConfig and returns a new Receiver
func NewReceiver(config ReceiveConfig) congestion.Receiver {
	r := &receiver{
		maxSeenSequenceNumber:       config.InitialSequenceNumber.Dec(),
		lastACKSequenceNumber:       config.InitialSequenceNumber.Dec(),
		lastDeliveredSequenceNumber: config.InitialSequenceNumber.Dec(),
		packetList:                  list.New(),
		dropped:                     map[uint32]struct{}{},
		bufferPackets:               config.BufferPackets,

		periodicACKInterval: config.PeriodicACKInterval,
		periodicNAKInterval: config.PeriodicNAKInterval,
		rtt:                 100_000, // as the connection's initial RTT
		maxReorderTolerance: config.ReorderTolerance,
		minReorderTolerance: config.MinReorderTolerance,
		reorderTolerance:    config.ReorderTolerance,

		avgPayloadSize: 1456, //  5.1.2. SRT's Default LiveCC Algorithm

		sendACK:               config.OnSendACK,
		sendNAK:               config.OnSendNAK,
		deliver:               config.OnDeliver,
		onSequenceDiscrepancy: config.OnSequenceDiscrepancy,
		onBufferFull:          config.OnBufferFull,
		now:                   config.Now,
	}

	if r.bufferPackets == 0 {
		r.bufferPackets = congestion.DefaultBufferPackets
	}

	if r.sendACK == nil {
		r.sendACK = func(seq circular.Number, light bool) {}
	}

	if r.sendNAK == nil {
		r.sendNAK = func(list []circular.Number) {}
	}

	if r.deliver == nil {
		r.deliver = func(p packet.Packet) {}
	}

	if r.onSequenceDiscrepancy == nil {
		r.onSequenceDiscrepancy = func(seq circular.Number) {}
	}

	if r.onBufferFull == nil {
		r.onBufferFull = func(seq circular.Number) {}
	}

	if r.now == nil {
		r.now = func() uint64 { return r.lastTick }
	}

	r.rate.last = 0
	r.rate.period = uint64(time.Second.Microseconds())

	return r
}

func (r *receiver) Stats() congestion.ReceiveStats {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.statistics.BytePayload = uint64(r.avgPayloadSize)
	r.statistics.MbpsEstimatedRecvBandwidth = r.rate.bytesPerSecond * 8 / 1024 / 1024
	r.statistics.MbpsEstimatedLinkCapacity = r.avgLinkCapacity * packet.MAX_PAYLOAD_SIZE * 8 / 1024 / 1024
	r.statistics.PktLossRate = r.rate.pktLossRate
	r.statistics.PktReorderTolerance = uint64(r.reorderTolerance)
	r.statistics.MsBuf = r.timespan()
	r.statistics.UsAvgBelatedTime = r.avgBelatedTime
	r.statistics.PktBufSize = uint64(r.bufferPackets - 1)
	r.statistics.PktAvailBuf = uint64(r.availableBuffer())

	return r.statistics
}

// AvailableBuffer returns how many packets the receive buffer has room for, see availableBuffer.
func (r *receiver) AvailableBuffer() uint32 {
	r.lock.Lock()
	defer r.lock.Unlock()

	return r.availableBuffer()
}

// availableBuffer returns how many packets the receive buffer has room for, as libsrt's CRcvBuffer::getAvailSize:
// its capacity, which is one packet less than its size, minus the packets that have been acknowledged, but not yet
// delivered. The caller must hold the lock.
func (r *receiver) availableBuffer() uint32 {
	capacity := r.bufferPackets - 1
	acknowledged := sequenceDistance(r.lastDeliveredSequenceNumber, r.lastACKSequenceNumber)

	if acknowledged >= capacity {
		return 0
	}

	return capacity - acknowledged
}

// timespan returns the timespan of the packets in the buffer in milliseconds. As in libsrt, it's the time
// from the first to the last packet in the buffer, including the packets behind a gap, plus one millisecond
// as the duration of a packet. Packets that are dropped only hold their place and are not taken into account.
// The caller must hold the lock.
func (r *receiver) timespan() uint64 {
	isDropped := func(e *list.Element) bool {
		_, ok := r.dropped[e.Value.(packet.Packet).Header().PacketSequenceNumber.Val()]
		return ok
	}

	first := r.packetList.Front()
	for first != nil && isDropped(first) {
		first = first.Next()
	}

	if first == nil {
		return 0
	}

	last := r.packetList.Back()
	for last != first && isDropped(last) {
		last = last.Prev()
	}

	start := first.Value.(packet.Packet).Header().PktTsbpdTime
	end := last.Value.(packet.Packet).Header().PktTsbpdTime

	if end < start {
		return 0
	}

	return (end-start)/1_000 + 1
}

func (r *receiver) PacketRate() (pps, bps, capacity float64) {
	r.lock.Lock()
	defer r.lock.Unlock()

	pps = r.rate.packetsPerSecond
	bps = r.rate.bytesPerSecond
	capacity = r.avgLinkCapacity

	return
}

func (r *receiver) Flush() {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.packetList = r.packetList.Init()
	clear(r.dropped)
	r.dropRanges = nil
	r.freshLoss = r.freshLoss[:0]
}

func (r *receiver) Push(pkt packet.Packet) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.push(pkt, false)
}

func (r *receiver) PushDropped(pkt packet.Packet) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.push(pkt, true)
}

// push puts a packet into the receiver queue. If dropped is true, the packet takes its place in the
// sequence, such that it will not be reported as missing, but it will not be delivered. The caller
// must hold the lock.
func (r *receiver) push(pkt packet.Packet, dropped bool) {
	if pkt == nil {
		return
	}

	// This is not really well (not at all) described in the specs. See core.cpp and window.h
	// and search for PUMASK_SEQNO_PROBE (0xF). Every 16th and 17th packet are
	// sent in pairs. This is used as a probe for the theoretical capacity of the link.
	if !pkt.Header().RetransmittedPacketFlag {
		probe := pkt.Header().PacketSequenceNumber.Val() & 0xF
		if probe == 0 {
			r.probeTime = time.Now()
			r.probeNextSeq = pkt.Header().PacketSequenceNumber.Inc()
		} else if probe == 1 && pkt.Header().PacketSequenceNumber.Equals(r.probeNextSeq) && !r.probeTime.IsZero() && pkt.Len() != 0 {
			// The time between packets scaled to a fully loaded packet
			diff := float64(time.Since(r.probeTime).Microseconds()) * (packet.MAX_PAYLOAD_SIZE / float64(pkt.Len()))
			if diff != 0 {
				// Here we're doing an average of the measurements.
				r.avgLinkCapacity = 0.875*r.avgLinkCapacity + 0.125*1_000_000/diff
			}
		} else {
			r.probeTime = time.Time{}
		}
	} else {
		r.probeTime = time.Time{}
	}

	r.nPackets++

	pktLen := pkt.Len()

	r.rate.packets++
	r.rate.bytes += pktLen

	r.statistics.Pkt++
	r.statistics.Byte += pktLen

	//pkt.PktTsbpdTime = pkt.Timestamp + r.delay
	if pkt.Header().RetransmittedPacketFlag {
		r.statistics.PktRetrans++
		r.statistics.ByteRetrans += pktLen

		r.rate.bytesRetrans += pktLen
	}

	//  5.1.2. SRT's Default LiveCC Algorithm
	r.avgPayloadSize = 0.875*r.avgPayloadSize + 0.125*float64(pktLen)

	if pkt.Header().PacketSequenceNumber.Lte(r.lastDeliveredSequenceNumber) {
		// Too old, because up until r.lastDeliveredSequenceNumber, we already delivered. As in libsrt, it's
		// counted as belated, not as dropped.
		r.belated(pkt)

		return
	}

	if pkt.Header().PacketSequenceNumber.Lte(r.lastACKSequenceNumber) {
		// Already acknowledged, ignoring. E.g. a retransmission of a packet that arrived meanwhile
		// out of order. As in libsrt, it is counted as belated, not as dropped.
		r.belated(pkt)

		return
	}

	// As in libsrt, the receive buffer spans bufferPackets sequence numbers, starting with the next packet
	// to deliver, and one of them always stays free. A packet past its end doesn't fit and is dropped,
	// before it can move maxSeen or register a loss. Otherwise a peer could make the buffer grow without
	// bounds, e.g. with a timestamp far in the future that blocks the delivery of all packets behind it.
	// The packet has already been counted as received above. Unlike libsrt, it's also counted as dropped,
	// such that the loss is visible in the statistics.
	if sequenceDistance(r.lastDeliveredSequenceNumber, pkt.Header().PacketSequenceNumber) >= r.bufferPackets {
		r.statistics.PktDrop++
		r.statistics.ByteDrop += pktLen
		r.statistics.PktBufferFull++

		r.onBufferFull(pkt.Header().PacketSequenceNumber)

		if r.packetList.Len() == 0 {
			// The sequence numbers jumped further than the buffer reaches, which can't be recovered from.
			// libsrt: "SEQUENCE DISCREPANCY. BREAKING CONNECTION."
			r.onSequenceDiscrepancy(pkt.Header().PacketSequenceNumber)
		}

		// libsrt: "No room to store incoming packet"
		pkt.Decommission()

		return
	}

	if pkt.Header().PacketSequenceNumber.Equals(r.maxSeenSequenceNumber.Inc()) {
		// In order, the packet we expected
		r.maxSeenSequenceNumber = r.skipDropped(pkt.Header().PacketSequenceNumber)
	} else if pkt.Header().PacketSequenceNumber.Lte(r.maxSeenSequenceNumber) {
		// Out of order, is it a missing piece? put it in the correct position
		var before *list.Element
		for e := r.packetList.Front(); e != nil; e = e.Next() {
			p := e.Value.(packet.Packet)

			if p.Header().PacketSequenceNumber == pkt.Header().PacketSequenceNumber {
				// Already received (has been sent more than once), ignoring. As in libsrt, it isn't counted as
				// dropped, it has been delivered or will be.
				r.statistics.PktDuplicate++
				r.statistics.ByteDuplicate += pktLen

				r.unlose(pkt)
				return
			} else if p.Header().PacketSequenceNumber.Gt(pkt.Header().PacketSequenceNumber) {
				before = e
				break
			}
		}
		// A DROPREQ can extend maxSeen past the last buffered packet. Accept
		// a packet in that tail if it arrives before the drop is acknowledged.
		if dropped {
			r.markDropped(pkt)
		} else {
			r.statistics.PktBuf++
			r.statistics.PktUnique++
			r.statistics.PktLate++
			r.statistics.ByteBuf += pktLen
			r.statistics.ByteUnique += pktLen
			r.statistics.ByteLate += pktLen
		}
		if before != nil {
			r.packetList.InsertBefore(pkt, before)
		} else {
			r.packetList.PushBack(pkt)
		}
		r.unlose(pkt)
		// Retransmissions count as sent in order; original late packets were reordered.
		r.inserted(pkt.Header().RetransmittedPacketFlag, pkt.Header().PacketSequenceNumber)

		return
	} else {
		// Too far ahead, there are some missing sequence numbers. The NAK is sent immediately or,
		// with a reorder tolerance (SRTO_LOSSMAXTTL), after that many more packets arrived.
		deadline := pkt.Header().PktTsbpdTime
		if last := r.packetList.Back(); last != nil {
			deadline = last.Value.(packet.Packet).Header().PktTsbpdTime
		}
		r.registerLoss(r.maxSeenSequenceNumber.Inc(), pkt.Header().PacketSequenceNumber.Dec(), deadline)

		// The distance is one more than the actual lost packets
		len := uint64(pkt.Header().PacketSequenceNumber.Distance(r.maxSeenSequenceNumber)) - 1
		r.statistics.PktLoss += len
		r.statistics.ByteLoss += len * uint64(r.avgPayloadSize)

		r.maxSeenSequenceNumber = r.skipDropped(pkt.Header().PacketSequenceNumber)
	}

	if dropped {
		r.markDropped(pkt)
	} else {
		r.statistics.PktBuf++
		r.statistics.PktUnique++

		r.statistics.ByteBuf += pktLen
		r.statistics.ByteUnique += pktLen
	}

	r.packetList.PushBack(pkt)

	r.inserted(true, pkt.Header().PacketSequenceNumber)
}

// belated counts a packet that arrived too late, and updates the moving average of how late belated packets are, as
// libsrt does: the first one is taken as is, later ones with a factor of 0.2. A packet that arrived below the ACK, but
// before its time to play, counts as not late. The caller must hold the lock.
func (r *receiver) belated(pkt packet.Packet) {
	r.statistics.PktBelated++
	r.statistics.ByteBelated += pkt.Len()

	late := 0.0
	if now := r.now(); now > pkt.Header().PktTsbpdTime {
		late = float64(now - pkt.Header().PktTsbpdTime)
	}

	if r.avgBelatedTime == 0 {
		r.avgBelatedTime = late
	} else {
		r.avgBelatedTime += (late - r.avgBelatedTime) * 0.2
	}
}

// skipped counts packets that are skipped at the delivery, because they didn't arrive in time, or because the sender
// dropped them (DROPREQ). They are lost, and as in libsrt they are counted as dropped, with the bytes estimated from
// the average payload size. The caller must hold the lock.
func (r *receiver) skipped(n uint64) {
	r.statistics.PktLost += n

	r.statistics.PktDrop += n
	r.statistics.ByteDrop += n * uint64(r.avgPayloadSize)
}

// markDropped marks a packet in the queue as dropped. As libsrt, it is counted as dropped right away.
// The caller must hold the lock.
func (r *receiver) markDropped(pkt packet.Packet) {
	r.dropped[pkt.Header().PacketSequenceNumber.Val()] = struct{}{}

	r.statistics.PktDrop++
	r.statistics.ByteDrop += pkt.Len()
}

func (r *receiver) periodicACK(now uint64) (ok bool, sequenceNumber circular.Number, lite bool) {
	r.lock.Lock()
	defer r.lock.Unlock()

	// 4.8.1. Packet Acknowledgement (ACKs, ACKACKs)
	if now-r.lastPeriodicACK < r.periodicACKInterval {
		if r.nPackets >= 64 {
			lite = true // Send light ACK
		} else {
			return
		}
	}

	ackSequenceNumber := r.lastACKSequenceNumber

	// Find the sequence number up until we have all in a row.
	// Where the first gap is (or at the end of the list) is where we can ACK to.

	for e := r.packetList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)
		ackSequenceNumber = r.skipDropped(ackSequenceNumber)

		// Skip packets that we already ACK'd.
		if p.Header().PacketSequenceNumber.Lte(ackSequenceNumber) {
			continue
		}

		// If there are packets that should have been delivered by now, move forward.
		if p.Header().PktTsbpdTime <= now {
			ackSequenceNumber = p.Header().PacketSequenceNumber
			continue
		}

		// Check if the packet is the next in the row.
		if p.Header().PacketSequenceNumber.Equals(ackSequenceNumber.Inc()) {
			ackSequenceNumber = p.Header().PacketSequenceNumber
			continue
		}

		break
	}
	ackSequenceNumber = r.skipDropped(ackSequenceNumber)

	ok = true
	sequenceNumber = ackSequenceNumber.Inc()

	// Keep track of the last ACK's sequence number. With this we can faster ignore
	// packets that come in late that have a lower sequence number.
	r.lastACKSequenceNumber = ackSequenceNumber
	r.pruneDrops()

	// Gaps up to the ACK'd sequence number are either filled or skipped (TLPKTDROP).
	// Either way, they must not be reported anymore.
	r.revokeFreshLoss(ackSequenceNumber)

	r.lastPeriodicACK = now
	r.nPackets = 0

	return
}

func (r *receiver) periodicNAK(now uint64) []circular.Number {
	r.lock.Lock()
	defer r.lock.Unlock()

	if now-r.lastPeriodicNAK < r.periodicNAKInterval {
		return nil
	}

	list := []circular.Number{}

	// Send a periodic NAK

	ackSequenceNumber := r.lastACKSequenceNumber

	// Send a NAK for all gaps.
	// Not all gaps might get announced because the size of the NAK packet is limited.
	for e := r.packetList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)

		// Skip packets that we already ACK'd.
		if p.Header().PacketSequenceNumber.Lte(ackSequenceNumber) {
			continue
		}

		// If this packet is not in sequence, we stop here and report that gap, except for the parts
		// that are still within the reorder tolerance (fresh losses): those are reported once their
		// TTL expired. Otherwise the periodic NAK reports every reordered packet that is delayed by
		// more than the NAK interval (20 ms), and the tolerance has no effect for such reordering.
		if !p.Header().PacketSequenceNumber.Equals(ackSequenceNumber.Inc()) {
			list = r.appendNotFresh(list, r.appendMissing(nil, ackSequenceNumber.Inc(), p.Header().PacketSequenceNumber.Dec()))
		}

		ackSequenceNumber = p.Header().PacketSequenceNumber
	}

	r.lastPeriodicNAK = now

	return list
}

func (r *receiver) Tick(now uint64) {
	r.lock.Lock()
	r.lastTick = now
	r.lock.Unlock()

	if ok, sequenceNumber, lite := r.periodicACK(now); ok {
		r.sendACK(sequenceNumber, lite)
	}

	r.lock.Lock()
	r.expireFreshLoss(now)
	r.lock.Unlock()

	if list := r.periodicNAK(now); len(list) != 0 {
		r.sendNAK(list)
	}

	// Deliver packets whose PktTsbpdTime is ripe
	r.lock.Lock()
	lastDeliveredSequenceNumber := r.lastDeliveredSequenceNumber
	removeList := make([]*list.Element, 0, r.packetList.Len())
	for e := r.packetList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)

		if p.Header().PacketSequenceNumber.Lte(r.lastACKSequenceNumber) && p.Header().PktTsbpdTime <= now {
			r.lastDeliveredSequenceNumber = p.Header().PacketSequenceNumber
			removeList = append(removeList, e)

			if _, ok := r.dropped[p.Header().PacketSequenceNumber.Val()]; ok {
				// A dropped packet only held its place in the sequence, it is not delivered
				delete(r.dropped, p.Header().PacketSequenceNumber.Val())
				p.Decommission()
				continue
			}

			r.statistics.PktBuf--
			r.statistics.ByteBuf -= p.Len()

			r.deliver(p)
		} else {
			break
		}
	}

	if len(removeList) != 0 {
		// Remove packets from buffer and count the number of actually lost packets
		for _, e := range removeList {
			p := e.Value.(packet.Packet)

			distance := lastDeliveredSequenceNumber.Distance(p.Header().PacketSequenceNumber)
			if distance > 1 {
				r.skipped(uint64(distance - 1))
			}

			lastDeliveredSequenceNumber = p.Header().PacketSequenceNumber

			r.packetList.Remove(e)
		}

		distance := lastDeliveredSequenceNumber.Distance(r.lastDeliveredSequenceNumber)
		if distance > 1 {
			r.skipped(uint64(distance - 1))
		}
	}
	r.lock.Unlock()

	r.lock.Lock()
	tdiff := now - r.rate.last // microseconds

	if tdiff > r.rate.period {
		r.rate.packetsPerSecond = float64(r.rate.packets) / (float64(tdiff) / 1000 / 1000)
		r.rate.bytesPerSecond = float64(r.rate.bytes) / (float64(tdiff) / 1000 / 1000)
		if r.rate.bytes != 0 {
			r.rate.pktLossRate = float64(r.rate.bytesRetrans) / float64(r.rate.bytes) * 100
		} else {
			r.rate.bytes = 0
		}

		r.rate.packets = 0
		r.rate.bytes = 0
		r.rate.bytesRetrans = 0

		r.rate.last = now
	}
	r.lock.Unlock()
}

func (r *receiver) SetRTT(rtt uint64) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.rtt = rtt
}

func (r *receiver) SetNAKInterval(nakInterval uint64) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.periodicNAKInterval = nakInterval
}

func (r *receiver) String(t uint64) string {
	var b strings.Builder

	b.WriteString(fmt.Sprintf("maxSeen=%d lastACK=%d lastDelivered=%d\n", r.maxSeenSequenceNumber.Val(), r.lastACKSequenceNumber.Val(), r.lastDeliveredSequenceNumber.Val()))

	r.lock.RLock()
	for e := r.packetList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)

		b.WriteString(fmt.Sprintf("   %d @ %d (in %d)\n", p.Header().PacketSequenceNumber.Val(), p.Header().PktTsbpdTime, int64(p.Header().PktTsbpdTime)-int64(t)))
	}
	r.lock.RUnlock()

	return b.String()
}
