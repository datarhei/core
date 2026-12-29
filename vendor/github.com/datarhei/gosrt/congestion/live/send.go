package live

import (
	"container/list"
	"sync"
	"time"

	"github.com/datarhei/gosrt/circular"
	"github.com/datarhei/gosrt/congestion"
	"github.com/datarhei/gosrt/packet"
)

// SendConfig is the configuration for the liveSend congestion control
type SendConfig struct {
	InitialSequenceNumber circular.Number
	DropThreshold         uint64
	MaxBW                 int64
	InputBW               int64
	MinInputBW            int64
	OverheadBW            int64
	FlowWindow            uint32 // packets, the flow window from the handshake; zero means unlimited
	OnDeliver             func(p packet.Packet)

	// OnSendDropRequest is called for a range of packets that the receiver requested (NAK), but that the sender
	// doesn't have anymore, because they have been acknowledged or dropped as too late. It's called with the
	// sender's lock held.
	OnSendDropRequest func(first, last circular.Number)
}

// sender implements the Sender interface
type sender struct {
	nextSequenceNumber circular.Number
	dropThreshold      uint64

	packetList *list.List // packets that haven't been sent yet
	lossList   *list.List // packets that have been sent, but not acknowledged yet
	lock       sync.RWMutex

	// Flow control, as in libsrt: a new packet is only sent while fewer packets are in flight (lossList) than
	// the receiver has room for. flowWindow is the room reported by the last full ACK, minus the packets that
	// have been acknowledged by light ACKs since then. maxFlowWindow is the flow window from the handshake,
	// which is the congestion window in libsrt's live mode. Zero means unlimited.
	flowWindow    int64
	maxFlowWindow int64
	lastACK       circular.Number

	avgPayloadSize float64 // bytes
	pktSndPeriod   float64 // microseconds
	maxBW          float64 // bytes/s
	inputBW        float64 // bytes/s
	overheadBW     float64 // percent

	statistics congestion.SendStats

	probeTime uint64

	rate struct {
		period uint64 // microseconds
		last   uint64

		bytes        uint64
		bytesSent    uint64
		bytesRetrans uint64

		estimatedInputBW float64 // bytes/s
		estimatedSentBW  float64 // bytes/s

		pktLossRate float64
	}

	deliver       func(p packet.Packet)
	onDropRequest func(first, last circular.Number)
}

// NewSender takes a SendConfig and returns a new Sender
func NewSender(config SendConfig) congestion.Sender {
	s := &sender{
		nextSequenceNumber: config.InitialSequenceNumber,
		dropThreshold:      config.DropThreshold,
		packetList:         list.New(),
		lossList:           list.New(),

		avgPayloadSize: packet.MAX_PAYLOAD_SIZE, //  5.1.2. SRT's Default LiveCC Algorithm
		maxBW:          float64(config.MaxBW),
		inputBW:        float64(config.InputBW),
		overheadBW:     float64(config.OverheadBW),

		deliver:       config.OnDeliver,
		onDropRequest: config.OnSendDropRequest,

		flowWindow:    int64(config.FlowWindow),
		maxFlowWindow: int64(config.FlowWindow),
		lastACK:       config.InitialSequenceNumber,
	}

	if s.deliver == nil {
		s.deliver = func(p packet.Packet) {}
	}

	if s.onDropRequest == nil {
		s.onDropRequest = func(first, last circular.Number) {}
	}

	s.maxBW = 128 * 1024 * 1024 // 1 Gbit/s
	s.pktSndPeriod = (s.avgPayloadSize + 16) * 1_000_000 / s.maxBW

	s.rate.period = uint64(time.Second.Microseconds())
	s.rate.last = 0

	return s
}

func (s *sender) Stats() congestion.SendStats {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.statistics.UsPktSndPeriod = s.pktSndPeriod
	s.statistics.BytePayload = uint64(s.avgPayloadSize)
	s.statistics.MsBuf = 0

	max := s.lossList.Back()
	min := s.lossList.Front()

	if max != nil && min != nil {
		s.statistics.MsBuf = (max.Value.(packet.Packet).Header().PktTsbpdTime - min.Value.(packet.Packet).Header().PktTsbpdTime) / 1_000
	}

	s.statistics.MbpsEstimatedInputBandwidth = s.rate.estimatedInputBW * 8 / 1024 / 1024
	s.statistics.MbpsEstimatedSentBandwidth = s.rate.estimatedSentBW * 8 / 1024 / 1024

	s.statistics.PktLossRate = s.rate.pktLossRate

	s.statistics.PktFlightSize = uint64(s.lossList.Len())
	s.statistics.PktFlowWindow = 0
	if s.flowWindow > 0 {
		s.statistics.PktFlowWindow = uint64(s.flowWindow)
	}

	return s.statistics
}

func (s *sender) Flush() {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.packetList = s.packetList.Init()
	s.lossList = s.lossList.Init()
}

func (s *sender) Push(p packet.Packet) {
	s.lock.Lock()
	defer s.lock.Unlock()

	if p == nil {
		return
	}

	// Give to the packet a sequence number
	p.Header().PacketSequenceNumber = s.nextSequenceNumber
	p.Header().PacketPositionFlag = packet.SinglePacket
	p.Header().OrderFlag = false
	p.Header().MessageNumber = 1

	s.nextSequenceNumber = s.nextSequenceNumber.Inc()

	pktLen := p.Len()

	s.statistics.PktBuf++
	s.statistics.ByteBuf += pktLen

	// Input bandwidth calculation
	s.rate.bytes += pktLen

	p.Header().Timestamp = uint32(p.Header().PktTsbpdTime & uint64(packet.MAX_TIMESTAMP))

	// Every 16th and 17th packet should be sent at the same time in order
	// for the receiver to determine the link capacity. Not really well
	// documented in the specs.
	// PktTsbpdTime is used for the timing of sending the packets. Here we
	// can modify it because it has already been used to set the packet's
	// timestamp.
	probe := p.Header().PacketSequenceNumber.Val() & 0xF
	if probe == 0 {
		s.probeTime = p.Header().PktTsbpdTime
	} else if probe == 1 {
		p.Header().PktTsbpdTime = s.probeTime
	}

	s.packetList.PushBack(p)
}

// windowAllows returns whether a new packet can be sent while inFlight packets haven't been acknowledged yet.
// The caller must hold the lock.
func (s *sender) windowAllows(inFlight int) bool {
	if s.maxFlowWindow == 0 {
		return true
	}

	return min(s.flowWindow, s.maxFlowWindow) > int64(inFlight)
}

func (s *sender) Tick(now uint64) {
	// Deliver packets whose PktTsbpdTime is ripe
	s.lock.Lock()
	removeList := make([]*list.Element, 0, s.packetList.Len())
	for e := s.packetList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)
		if p.Header().PktTsbpdTime <= now {
			// The receiver has no room for more packets. They wait until it has, or until they are too late.
			if !s.windowAllows(s.lossList.Len() + len(removeList)) {
				break
			}

			s.statistics.Pkt++
			s.statistics.PktUnique++

			pktLen := p.Len()

			s.statistics.Byte += pktLen
			s.statistics.ByteUnique += pktLen

			s.statistics.UsSndDuration += uint64(s.pktSndPeriod)

			//  5.1.2. SRT's Default LiveCC Algorithm
			s.avgPayloadSize = 0.875*s.avgPayloadSize + 0.125*float64(pktLen)

			s.rate.bytesSent += pktLen

			s.deliver(p)
			removeList = append(removeList, e)
		} else {
			break
		}
	}

	for _, e := range removeList {
		s.lossList.PushBack(e.Value)
		s.packetList.Remove(e)
	}

	// Packets that are held back by the flow window are dropped as well, if they're too late. As in libsrt,
	// they keep their sequence number, and the receiver skips the gap.
	removeList = removeList[:0]
	for e := s.packetList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)

		if p.Header().PktTsbpdTime+s.dropThreshold > now {
			break
		}

		removeList = append(removeList, e)
	}

	for _, e := range removeList {
		p := e.Value.(packet.Packet)

		s.statistics.PktDrop++
		s.statistics.ByteDrop += p.Len()
		s.statistics.PktDropUnsent++
		s.statistics.ByteDropUnsent += p.Len()

		s.statistics.PktBuf--
		s.statistics.ByteBuf -= p.Len()

		s.packetList.Remove(e)
		p.Decommission()
	}
	s.lock.Unlock()

	s.lock.Lock()
	removeList = make([]*list.Element, 0, s.lossList.Len())
	for e := s.lossList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)

		if p.Header().PktTsbpdTime+s.dropThreshold <= now {
			// Dropped packet because too old. As in libsrt, it's counted as dropped, not as lost: a loss is
			// counted when the receiver reports it.
			s.statistics.PktDrop++
			s.statistics.ByteDrop += p.Len()

			removeList = append(removeList, e)
		}
	}

	// These packets are not needed anymore (too late)
	for _, e := range removeList {
		p := e.Value.(packet.Packet)

		s.statistics.PktBuf--
		s.statistics.ByteBuf -= p.Len()

		s.lossList.Remove(e)

		// This packet has been ACK'd and we don't need it anymore
		p.Decommission()
	}
	s.lock.Unlock()

	s.lock.Lock()
	tdiff := now - s.rate.last

	if tdiff > s.rate.period {
		s.rate.estimatedInputBW = float64(s.rate.bytes) / (float64(tdiff) / 1000 / 1000)
		s.rate.estimatedSentBW = float64(s.rate.bytesSent) / (float64(tdiff) / 1000 / 1000)
		if s.rate.bytesSent != 0 {
			s.rate.pktLossRate = float64(s.rate.bytesRetrans) / float64(s.rate.bytesSent) * 100
		} else {
			s.rate.pktLossRate = 0
		}

		s.rate.bytes = 0
		s.rate.bytesSent = 0
		s.rate.bytesRetrans = 0

		s.rate.last = now
	}
	s.lock.Unlock()
}

func (s *sender) ACK(sequenceNumber circular.Number) {
	s.lock.Lock()
	defer s.lock.Unlock()

	// As in libsrt, the packets that are acknowledged now take up room in the receiver's buffer until they
	// are delivered. A full ACK reports the room afterwards, see FlowWindow.
	if sequenceNumber.Gt(s.lastACK) {
		s.flowWindow -= int64(s.lastACK.Distance(sequenceNumber))
		s.lastACK = sequenceNumber
	}

	removeList := make([]*list.Element, 0, s.lossList.Len())
	for e := s.lossList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)
		if p.Header().PacketSequenceNumber.Lt(sequenceNumber) {
			// Remove packet from buffer because it has been successfully transmitted
			removeList = append(removeList, e)
		} else {
			break
		}
	}

	// These packets are not needed anymore (ACK'd)
	for _, e := range removeList {
		p := e.Value.(packet.Packet)

		s.statistics.PktBuf--
		s.statistics.ByteBuf -= p.Len()

		s.lossList.Remove(e)

		// This packet has been ACK'd and we don't need it anymore
		p.Decommission()
	}

	s.pktSndPeriod = (s.avgPayloadSize + 16) * 1000000 / s.maxBW
}

// FlowWindow sets the number of packets the receiver has room for, as reported by a full or small ACK. An
// ACK that is older than the last one is ignored.
func (s *sender) FlowWindow(sequenceNumber circular.Number, packets uint32) {
	s.lock.Lock()
	defer s.lock.Unlock()

	if sequenceNumber.Lt(s.lastACK) {
		return
	}

	s.flowWindow = int64(packets)
}

// requestDrops asks the receiver to stop requesting the packets of the NAK that the sender doesn't have anymore,
// because they have been acknowledged or dropped as too late, as libsrt (CUDT::processCtrlLossReport): it sends a
// drop request (DROPREQ) for the part of each range before the oldest packet that the sender still holds, which
// corresponds to libsrt's last ACK, as libsrt moves it past the packets that it drops. It does so for every NAK,
// such that a lost drop request is repeated with the next NAK. Packets that haven't been sent yet are not
// requested by a valid NAK and are ignored. The caller must hold the lock.
func (s *sender) requestDrops(sequenceNumbers []circular.Number) {
	// The oldest packet that the sender still holds, and the last one that it has sent
	oldest, lastSent := s.nextSequenceNumber, s.nextSequenceNumber.Dec()
	if e := s.packetList.Front(); e != nil {
		oldest = e.Value.(packet.Packet).Header().PacketSequenceNumber
		lastSent = oldest.Dec()
	}
	if e := s.lossList.Front(); e != nil {
		oldest = e.Value.(packet.Packet).Header().PacketSequenceNumber
	}

	for i := 0; i+1 < len(sequenceNumbers); i += 2 {
		first, last := sequenceNumbers[i], sequenceNumbers[i+1]

		if first.Gt(last) || first.Gt(lastSent) || !first.Lt(oldest) {
			continue
		}

		if !last.Lt(oldest) {
			// The rest of the range is retransmitted
			last = oldest.Dec()
		}

		s.onDropRequest(first, last)
	}
}

func (s *sender) NAK(sequenceNumbers []circular.Number) {
	if len(sequenceNumbers) == 0 {
		return
	}

	s.lock.Lock()
	defer s.lock.Unlock()

	s.requestDrops(sequenceNumbers)

	// The oldest packets go first, as in libsrt. They are the next ones to be
	// delivered, and once the receiver has a packet that is overdue, it skips
	// all that are still missing before it.
	for e := s.lossList.Front(); e != nil; e = e.Next() {
		p := e.Value.(packet.Packet)

		for i := 0; i < len(sequenceNumbers); i += 2 {
			if p.Header().PacketSequenceNumber.Gte(sequenceNumbers[i]) && p.Header().PacketSequenceNumber.Lte(sequenceNumbers[i+1]) {
				s.statistics.PktRetrans++
				s.statistics.Pkt++
				s.statistics.PktLoss++

				s.statistics.ByteRetrans += p.Len()
				s.statistics.Byte += p.Len()
				s.statistics.ByteLoss += p.Len()

				//  5.1.2. SRT's Default LiveCC Algorithm
				s.avgPayloadSize = 0.875*s.avgPayloadSize + 0.125*float64(p.Len())

				s.rate.bytesSent += p.Len()
				s.rate.bytesRetrans += p.Len()

				p.Header().RetransmittedPacketFlag = true
				s.deliver(p)
			}
		}
	}
}

func (s *sender) SetDropThreshold(threshold uint64) {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.dropThreshold = threshold
}
