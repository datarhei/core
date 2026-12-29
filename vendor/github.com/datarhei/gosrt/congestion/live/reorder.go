package live

import (
	"github.com/datarhei/gosrt/circular"
	"github.com/datarhei/gosrt/packet"
)

// The handling of reordered packets follows libsrt (SRTO_LOSSMAXTTL, CUDT::unlose and m_FreshLoss in core.cpp).
// A gap in the sequence numbers is not reported with an immediate NAK, but only after the reorder tolerance
// number of packets arrived and the gap is still not filled. The reorder tolerance starts with the max. value
// (LossMaxTTL). It is increased up to that value if an original packet arrives out of order, and it is decreased
// as long as packets arrive in order, but not below the min. value (LossMinTTL, not a libsrt option).
//
// Unlike libsrt, the ranges of missing packets are maintained further if the tolerance decreased to 0. libsrt
// leaves them untouched until the tolerance increases again, and then it may send a NAK for packets that already
// arrived or were dropped in the meantime.
//
// Deliberate deviations from libsrt. The first two are for packets that travel over several paths (link
// bonding), where the packets of the slower path arrive as runs of late packets:
//
//   - The periodic NAK skips fresh losses, i.e. gaps that are still within the reorder tolerance. libsrt
//     reports every gap in the loss list there, fresh losses included (checkNAKTimer), so any reordering
//     by more than the NAK interval is NAKed and the tolerance has no effect for it.
//   - A late packet ages only the gaps before it, not those after it. In libsrt every packet decreases the
//     TTL of all fresh losses, so a run of late packets would let the gaps they are still to fill expire.
//   - The deadline check: a fresh loss is also reported once a retransmission requested any later wouldn't
//     arrive before the missing packets are due (smoothed RTT plus a margin before the PktTsbpdTime of the
//     packet before the gap), even if its TTL isn't used up. The tolerance counts packets, so at a low packet
//     rate it can take longer than the latency. libsrt has no such check. See expireFreshLoss.

// freshLoss is a range of missing packets that is reported with a NAK after ttl more packets arrived, or
// earlier if a retransmission requested later wouldn't arrive before deadline.
type freshLoss struct {
	from     circular.Number
	to       circular.Number
	ttl      int
	deadline uint64 // PktTsbpdTime of the last packet before the range, 0 = none
}

// registerLoss registers a range of missing packets. If there's no reorder tolerance, a NAK is sent immediately.
// deadline is the PktTsbpdTime of the last packet before the range (0 = unknown); the missing packets are due
// no later than the packet after it. The caller must hold the lock.
func (r *receiver) registerLoss(from, to circular.Number, deadline uint64) {
	missing := r.appendMissing(nil, from, to)
	if r.reorderTolerance == 0 {
		if len(missing) != 0 {
			r.sendNAK(missing)
		}
		return
	}

	for i := 0; i < len(missing); i += 2 {
		r.freshLoss = append(r.freshLoss, freshLoss{
			from:     missing[i],
			to:       missing[i+1],
			ttl:      int(r.reorderTolerance),
			deadline: deadline,
		})
	}
}

// inserted is called after a packet with sequence number seq has been added to the buffer. The ranges of
// missing packets whose TTL expired are reported with a NAK, and the TTL of the ranges before seq is
// decreased: the tolerance counts the packets that followed a gap. A late packet doesn't age the gaps
// after it; with several paths, the packets of the slower path arrive as a run of late packets, and
// counting them against the gaps they are still to fill would let those expire early.
// The caller must hold the lock.
func (r *receiver) inserted(inOrder bool, seq circular.Number) {
	if len(r.freshLoss) != 0 {
		list := []circular.Number{}

		i := 0
		for ; i < len(r.freshLoss) && r.freshLoss[i].ttl <= 0; i++ {
			list = append(list, r.freshLoss[i].from, r.freshLoss[i].to)
		}

		r.freshLoss = append(r.freshLoss[:0], r.freshLoss[i:]...)

		for i := range r.freshLoss {
			if seq.Gt(r.freshLoss[i].to) {
				r.freshLoss[i].ttl--
			}
		}

		if len(list) != 0 {
			r.sendNAK(list)
		}
	}

	// After 50 packets in a row that were sent in order, decrease the reorder tolerance.
	if inOrder {
		r.consecOrdered++
		if r.consecOrdered >= 50 {
			r.consecOrdered = 0
			r.decreaseReorderTolerance()
		}
	}
}

// lossRetransmitMargin is added to the RTT for the time a retransmission needs, in microseconds.
const lossRetransmitMargin = 20_000

// expireFreshLoss reports the ranges of missing packets that can't wait for the reorder tolerance anymore:
// a retransmission requested any later wouldn't arrive before the packets are due. The tolerance counts
// packets, so at a low packet rate it can take longer than the latency. A retransmission needs a round
// trip; a margin covers the tick and the sender. If even half of that isn't left, a retransmission can't
// make it anyway; such a range is left to the tolerance, so that an original that is still on its way
// doesn't trigger a useless retransmission.
//
// The smoothed RTT is used, not RTT + 4*RTTVar as for the NAK interval: on paths with a large RTT
// variance (e.g. cellular), that would report gaps far too early, and originals that arrive in time
// would be retransmitted anyway. The caller must hold the lock.
func (r *receiver) expireFreshLoss(now uint64) {
	if len(r.freshLoss) == 0 {
		return
	}

	reserve := r.rtt + lossRetransmitMargin
	list := []circular.Number{}
	kept := r.freshLoss[:0]
	for _, l := range r.freshLoss {
		if l.deadline > now {
			if left := l.deadline - now; left <= reserve && left >= reserve/2 {
				list = append(list, l.from, l.to)
				continue
			}
		}
		kept = append(kept, l)
	}
	r.freshLoss = kept

	if len(list) != 0 {
		r.sendNAK(list)
	}
}

// unlose is called for a packet that arrived with a sequence number lower than the highest received sequence
// number, i.e. it filled a gap or it's a redundant copy. It is removed from the ranges of missing packets and,
// if it's an original packet, the reorder tolerance is adjusted. The caller must hold the lock.
func (r *receiver) unlose(pkt packet.Packet) {
	original := !pkt.Header().RetransmittedPacketFlag
	increasedTolerance := false

	if original {
		distance := uint64(r.maxSeenSequenceNumber.Distance(pkt.Header().PacketSequenceNumber))
		if distance > r.statistics.PktReorderDistance {
			r.statistics.PktReorderDistance = distance
		}

		if distance > uint64(r.reorderTolerance) {
			r.reorderTolerance = uint32(min(distance, uint64(r.maxReorderTolerance)))
			increasedTolerance = true
		}
	}

	hadTTL := r.removeFreshLoss(pkt.Header().PacketSequenceNumber)

	if r.reorderTolerance == 0 || !original {
		return
	}

	r.consecOrdered = 0

	if increasedTolerance {
		r.consecEarly = 0
	} else if hadTTL > 2 {
		// The packet arrived quite early. After 10 times in a row, decrease the reorder tolerance.
		r.consecEarly++
		if r.consecEarly >= 10 {
			r.consecEarly = 0
			r.decreaseReorderTolerance()
		}
	}
}

// decreaseReorderTolerance decreases the reorder tolerance and the reorder distance by one, unless the tolerance
// is at its min. value (LossMinTTL). The caller must hold the lock.
func (r *receiver) decreaseReorderTolerance() {
	if r.reorderTolerance <= r.minReorderTolerance {
		return
	}

	r.reorderTolerance--

	if r.statistics.PktReorderDistance > 0 {
		r.statistics.PktReorderDistance--
	}
}

// appendNotFresh appends the ranges of missing (pairs of first, last) to list, minus the ranges of
// fresh losses, which are reported when their TTL expires. The caller must hold the lock.
func (r *receiver) appendNotFresh(list, missing []circular.Number) []circular.Number {
	for i := 0; i+1 < len(missing); i += 2 {
		first, last := missing[i], missing[i+1]
		for _, l := range r.freshLoss {
			if l.to.Lt(first) {
				continue
			}
			if l.from.Gt(last) {
				break
			}
			if l.from.Gt(first) {
				list = append(list, first, l.from.Dec())
			}
			first = l.to.Inc()
			if first.Gt(last) {
				break
			}
		}
		if !first.Gt(last) {
			list = append(list, first, last)
		}
	}
	return list
}

// removeFreshLoss removes a sequence number from the ranges of missing packets. It returns the TTL
// the range had, or 0 if the sequence number is not in any range. The caller must hold the lock.
func (r *receiver) removeFreshLoss(seq circular.Number) int {
	for i := range r.freshLoss {
		l := &r.freshLoss[i]

		if seq.Lt(l.from) || seq.Gt(l.to) {
			continue
		}

		ttl := l.ttl

		switch {
		case l.from.Equals(l.to):
			r.freshLoss = append(r.freshLoss[:i], r.freshLoss[i+1:]...)
		case seq.Equals(l.from):
			l.from = seq.Inc()
		case seq.Equals(l.to):
			l.to = seq.Dec()
		default:
			// Split the range
			upper := *l
			upper.from = seq.Inc()
			l.to = seq.Dec()

			r.freshLoss = append(r.freshLoss[:i+1], append([]freshLoss{upper}, r.freshLoss[i+1:]...)...)
		}

		return ttl
	}

	return 0
}

// revokeFreshLoss removes all sequence numbers up to and including seq from the ranges of missing packets,
// because they will not be delivered anymore. The caller must hold the lock.
func (r *receiver) revokeFreshLoss(seq circular.Number) {
	kept := r.freshLoss[:0]
	for _, l := range r.freshLoss {
		if l.to.Lte(seq) {
			continue
		}

		if l.from.Lte(seq) {
			l.from = seq.Inc()
		}

		kept = append(kept, l)
	}

	r.freshLoss = kept
}

// dropFreshLoss subtracts an inclusive sender drop without changing the TTL or
// expiration order of surviving ranges. The caller must hold the lock.
func (r *receiver) dropFreshLoss(first, last circular.Number) {
	if len(r.freshLoss) == 0 {
		return
	}

	// A contiguous drop can split at most one existing loss range. Use a
	// separate slice so that splitting cannot overwrite an unread entry.
	kept := make([]freshLoss, 0, len(r.freshLoss)+1)
	for _, loss := range r.freshLoss {
		if loss.to.Lt(first) || loss.from.Gt(last) {
			kept = append(kept, loss)
			continue
		}
		if loss.from.Lt(first) {
			lower := loss
			lower.to = first.Dec()
			kept = append(kept, lower)
		}
		if loss.to.Gt(last) {
			upper := loss
			upper.from = last.Inc()
			kept = append(kept, upper)
		}
	}
	r.freshLoss = kept
}
