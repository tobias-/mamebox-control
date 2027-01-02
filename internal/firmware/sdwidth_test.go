package firmware

import "testing"

func TestSelectWideBus(t *testing.T) {
	for _, tc := range []struct {
		app, width uint32
		calls      int
		want       bool
	}{
		{0, 0, 1, false},
		{1<<22 | 32, 0, 1, false},
		{32, 1 << 22, 2, false},
		{32, 0, 2, true},
	} {
		calls := 0
		got := selectWideBus(0x12340000, func(cmd, arg, flags uint32) (uint32, bool) {
			calls++
			if flags != sdR1 {
				t.Fatal("expected R1")
			}
			if calls == 1 && cmd == 55 && arg == 0x12340000 {
				return tc.app, true
			}
			if calls == 2 && cmd == 6 && arg == 2 {
				return tc.width, true
			}
			t.Fatalf("unexpected command %d %x", cmd, arg)
			return 0, false
		})
		if got != tc.want || calls != tc.calls {
			t.Fatalf("%+v: got %v after %d calls", tc, got, calls)
		}
	}
}
