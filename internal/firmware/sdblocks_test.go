package firmware

import "testing"

func TestSDRequests(t *testing.T) {
	for _, tc := range []struct {
		write     bool
		count     int
		cmd, mode uint32
	}{
		{false, 1, 17, 16}, {true, 1, 24, 0},
		{false, 32, 18, 54}, {true, 2, 25, 38},
	} {
		for _, hc := range []bool{false, true} {
			cmd, arg, mode, ok := sdRequest(7, tc.count*pageBytes, tc.write, hc)
			want := uint32(7)
			if !hc {
				want *= pageBytes
			}
			if !ok || cmd != tc.cmd || mode != tc.mode || arg != want {
				t.Fatalf("%+v: got %d %d %d", tc, cmd, arg, mode)
			}
		}
	}
	for _, size := range []int{0, 513, 33 * pageBytes} {
		if _, _, _, ok := sdRequest(0, size, true, true); ok {
			t.Fatal("invalid length accepted")
		}
	}
	if _, _, _, ok := sdRequest(^uint32(0), 1024, true, true); ok {
		t.Fatal("wrapped LBA")
	}
}

type batchCard struct {
	blockDevice
	calls []uint32
	fail  bool
}

func (c *batchCard) transfer(lba uint32, buf []byte, write bool) bool {
	c.calls = append(c.calls, lba, uint32(len(buf)))
	return !c.fail && write && buf[len(buf)-1] == 0
}

func TestKernelRuns(t *testing.T) {
	card := &batchCard{}
	v := volume{card: card}
	sectors := []uint32{20, 21, 40, 41}
	img := make([]byte, 3*pageBytes+1)
	img[0] = 1
	if !v.kernelData(sectors, img, true, false) || len(card.calls) != 4 ||
		card.calls[0] != 20 || card.calls[1] != 1024 || card.calls[2] != 40 || card.calls[3] != 1024 {
		t.Fatal(card.calls)
	}
	card.fail = true
	if v.kernelData(sectors, img, true, false) || len(card.calls) != 6 {
		t.Fatal("continued after failed batch")
	}
}
