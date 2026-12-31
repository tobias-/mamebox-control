package firmware

// Each fault starts with a long green marker and a pause. Only the short
// flashes that follow count towards the code. All times are in microseconds.
type faultSignal struct {
	since, hold uint32
	step        int
}

// light advances at most one step per poll so a late poll cannot skip a flash.
// Odd steps are lit. Step zero is the dark interval between groups.
func (s *faultSignal) light(code int, now uint32) bool {
	if now-s.since >= s.hold {
		s.since = now
		s.step++
		switch s.step {
		case 1:
			s.hold = 1_000_000
		case 2:
			s.hold = 500_000
		case 2 + 2*code:
			s.step = 0
			s.hold = 1_380_000
		default:
			if s.step%2 == 1 {
				s.hold = 120_000
			} else {
				s.hold = 180_000
			}
		}
	}
	return s.step%2 == 1
}
