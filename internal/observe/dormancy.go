package observe

const (
	Active   = "active"
	IdleWarm = "idle_warm"
	Dormant  = "dormant"
)

// SeatLifecycle reports local process evidence only. An empty State means
// insufficient evidence, such as quarantine without confirmed exit.
type SeatLifecycle struct {
	State           string `json:"state"`
	InFlight        bool   `json:"in_flight"`
	PendingApproval bool   `json:"pending_approval"`
	TransportBroken bool   `json:"transport_broken"`
	ExitConfirmed   bool   `json:"exit_confirmed"`
}

// Lifecycle requires the owner to confirm the whole tree has exited. A live,
// healthy idle seat must still be within its owner-managed grace period.
func Lifecycle(inFlight, pending, broken, exitConfirmed bool) SeatLifecycle {
	s := SeatLifecycle{
		InFlight: inFlight, PendingApproval: pending,
		TransportBroken: broken, ExitConfirmed: exitConfirmed,
	}
	switch {
	case inFlight || pending:
		s.State = Active
	case exitConfirmed:
		s.State = Dormant
	case !broken:
		s.State = IdleWarm
	}
	return s
}

// recordLifecycle copies one observation and reports whether compaction must
// wait. A legacy in-flight signal always takes precedence over idle telemetry.
func (s *Snapshot) recordLifecycle(in SeatObserveInput) bool {
	if in.Lifecycle == nil {
		return in.InFlight
	}
	m := *in.Lifecycle
	sample := Lifecycle(in.InFlight || m.InFlight, m.PendingApproval, m.TransportBroken, m.ExitConfirmed)
	if sample.State == IdleWarm && m.State != IdleWarm {
		sample.State = "" // missing exit evidence alone cannot prove a live process
	}
	if in.Seat != "" {
		if s.SeatLifecycles == nil {
			s.SeatLifecycles = make(map[string]SeatLifecycle)
		}
		s.SeatLifecycles[in.Seat] = sample
	}
	return sample.State == Active || sample.State == ""
}
