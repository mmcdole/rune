package network

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// corpusSeeds returns slices of the checked-in replay corpora (test/replay)
// as fuzz seeds: negotiation, GMCP, prompts, and ANSI-heavy combat text.
func corpusSeeds(f *testing.F) [][]byte {
	f.Helper()
	var seeds [][]byte
	for _, name := range []string{"combat", "session"} {
		data, err := os.ReadFile(filepath.Join("..", "test", "replay", "testdata", name+".bin"))
		if err != nil {
			f.Fatal(err)
		}
		for start := 0; start < len(data) && len(seeds) < 64; start += 2111 {
			seeds = append(seeds, data[start:min(len(data), start+700)])
		}
	}
	return seeds
}

// parserTrace renders parser output in a chunking-independent form: adjacent
// data events merge, every other event is printed in order.
func parserTrace(feed func(p *Parser) ([]telnetEvent, []byte, bool)) string {
	p := NewParser()
	var out bytes.Buffer
	var data []byte
	flush := func() {
		if len(data) > 0 {
			fmt.Fprintf(&out, "data %q\n", data)
			data = nil
		}
	}
	evs, mccpRest, startMCCP := feed(p)
	for _, ev := range evs {
		if ev.kind == telnetEventData {
			data = append(data, ev.data...)
			continue
		}
		flush()
		fmt.Fprintf(&out, "%d %d %d %q\n", ev.kind, ev.command, ev.option, ev.data)
	}
	flush()
	if startMCCP {
		fmt.Fprintf(&out, "mccp %q\n", mccpRest)
	}
	fmt.Fprintf(&out, "buffered %q discarding %v\n", p.buffer, p.discarding)
	return out.String()
}

// FuzzParserChunking checks that parser effects do not depend on how the
// stream is split into reads (docs/testing.md), using two split points.
//
//	go test ./network -run '^$' -fuzz FuzzParserChunking -fuzztime 2m
func FuzzParserChunking(f *testing.F) {
	for _, seed := range corpusSeeds(f) {
		f.Add(seed, uint16(len(seed)/3), uint16(len(seed)/2))
	}
	f.Add([]byte{cmdIAC, cmdSB, optGMCP, 'a', cmdIAC, cmdIAC, cmdSE, 'b', cmdIAC, cmdSE, 'c'}, uint16(5), uint16(7))
	f.Fuzz(func(t *testing.T, data []byte, a, b uint16) {
		i, j := int(a)%(len(data)+1), int(b)%(len(data)+1)
		if i > j {
			i, j = j, i
		}
		whole := parserTrace(func(p *Parser) ([]telnetEvent, []byte, bool) {
			evs, rest, startMCCP := p.receive(bytes.Clone(data))
			return append([]telnetEvent(nil), evs...), rest, startMCCP
		})
		split := parserTrace(func(p *Parser) ([]telnetEvent, []byte, bool) {
			var evs []telnetEvent
			parts := [][]byte{data[:i], data[i:j], data[j:]}
			for idx, part := range parts {
				partEvs, rest, startMCCP := p.receive(bytes.Clone(part))
				evs = append(evs, partEvs...)
				if startMCCP {
					var mccpRest []byte
					mccpRest = append(mccpRest, rest...)
					for _, tail := range parts[idx+1:] {
						mccpRest = append(mccpRest, tail...)
					}
					return evs, mccpRest, true
				}
			}
			return evs, nil, false
		})
		if whole != split {
			t.Fatalf("split at %d,%d changed parser output\nwhole:\n%s\nsplit:\n%s", i, j, whole, split)
		}
	})
}

// BenchmarkParserReceive is steady-state parsing of the combat corpus in
// 1460-byte reads.
func BenchmarkParserReceive(b *testing.B) {
	data, err := os.ReadFile(filepath.Join("..", "test", "replay", "testdata", "combat.bin"))
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		p := NewParser()
		for off := 0; off < len(data); off += 1460 {
			p.receive(data[off:min(len(data), off+1460)])
		}
	}
}

// BenchmarkParserUnterminatedSubnegotiation feeds 4 KiB reads after an
// IAC SB that never ends. The parser resumes its scan where the previous
// read stopped, and past maxSubnegotiation it stops buffering, so cost
// grows linearly and memory stays bounded.
func BenchmarkParserUnterminatedSubnegotiation(b *testing.B) {
	chunk := bytes.Repeat([]byte("x"), 4096)
	for _, total := range []int{64 << 10, 256 << 10, 1 << 20} {
		b.Run(fmt.Sprintf("bytes=%d", total), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				p := NewParser()
				p.receive([]byte{cmdIAC, cmdSB, optGMCP})
				for range total / len(chunk) {
					if evs, _, _ := p.receive(chunk); len(evs) != 0 {
						b.Fatal("unterminated subnegotiation produced events")
					}
				}
			}
			b.ReportMetric(float64(total), "buffered-B")
		})
	}
}
