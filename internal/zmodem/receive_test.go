package zmodem

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestSender(t *testing.T) {
	sz, err := exec.LookPath("sz")
	if err != nil {
		t.Skip("install lrzsz for interoperability tests")
	}
	for _, prompt := range []bool{false, true} {
		want := make([]byte, 20003)
		for i := range want {
			want[i] = byte(i)
		}
		path := t.TempDir() + "/kernel.img"
		if err := os.WriteFile(path, want, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		args := []string{"-bq", path}
		if prompt {
			args = append([]string{"-o"}, args...)
		}
		cmd := exec.CommandContext(ctx, sz, args...)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		r := New(65536, prompt)
		var got []byte
		buf := make([]byte, 4096)
		for r.Event != Done {
			if r.Reply != "" {
				if _, err = in.Write([]byte(r.Reply)); err != nil {
					t.Fatal(err)
				}
				r.Reply = ""
			}
			n, err := out.Read(buf)
			if err != nil {
				t.Fatalf("prompt=%t read %v frame %d phase %d position %d", prompt, err, r.frame, r.phase, r.position)
			}
			for _, c := range buf[:n] {
				r.Feed(c)
				switch r.Event {
				case Failed:
					t.Fatalf("prompt=%t failed at byte %02x frame=%d phase=%d pos=%d n=%d hdr=%x", prompt, c, r.frame, r.phase, r.position, r.n, r.hdr)
				case Write:
					got = append(got, r.Data()...)
					r.Accept()
				case Open, Close:
					r.Accept()
				}
				if r.Reply != "" {
					if _, err = in.Write([]byte(r.Reply)); err != nil {
						t.Fatal(err)
					}
					r.Reply = ""
				}
			}
		}
		if err = cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatal("transfer differs")
		}
	}
}

func TestRejectMalformed(t *testing.T) {
	for name, wire := range map[string]string{
		"cancel":             "\x18\x18\x18\x18\x18",
		"ctrl-c":             "\x03",
		"header CRC":         "**\x18B00000000000001",
		"bad hex":            "**\x18B000000000000gg",
		"bad escape":         "*\x18A\x18\x07",
		"premature finish":   "**\x18B0800000000022d",
		"bad data CRC":       "*\x18A\x04\x00\x00\x00\x01\x99\x27kernel.img\x00123\x00\x18k\x00\x00",
		"subpacket too long": "*\x18A\x04\x00\x00\x00\x01\x99\x27" + string(bytes.Repeat([]byte{'a'}, 8193)),
	} {
		t.Run(name, func(t *testing.T) {
			r := New(65536, false)
			for _, b := range []byte(wire) {
				r.Feed(b)
				if r.Event != Receiving {
					break
				}
			}
			if r.Event != Failed {
				t.Fatal("accepted malformed transfer")
			}
		})
	}
}

func TestMetadataAndOffsets(t *testing.T) {
	for _, meta := range []string{"foo", "x\x00", "x\x00-1", "x\x000", "x\x001000", "x\x004294967296"} {
		r := New(999, false)
		r.frame = zfile
		r.n = copy(r.block[:], meta)
		r.checkPacket()
		if r.Event != Failed {
			t.Fatalf("accepted size %q", meta)
		}
	}
	r := New(999, false)
	r.Size = 20
	r.position = 15
	r.frame = zdata
	r.n = 10
	r.checkPacket()
	if r.Event != Failed {
		t.Fatal("accepted more than announced file size")
	}
}
