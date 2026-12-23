package e2e

import (
	"testing"

	"github.com/mmcdole/rune/ui"
)

func TestOutputSizeReportedOnceSettled(t *testing.T) {
	c := newClient(t, "")
	c.connect()
	report := func(height byte) []byte {
		return []byte{bIAC, bSB, bNAWS, 0, 70, 0, height, bIAC, bSE}
	}

	c.mud.write([]byte{bIAC, bDO, bNAWS})
	c.mud.expect([]byte{bIAC, bSB, bNAWS, 0, 80, 0, 24, bIAC, bSE}, "size on DO")

	for _, height := range []int{28, 20, 25} {
		c.ui.events <- ui.OutputSizeChangedMsg{Width: 70, Height: height}
	}
	c.mud.expect(report(25), "settled size")
	if c.mud.sent(report(28)) || c.mud.sent(report(20)) {
		t.Fatal("reported a size before it settled")
	}

	// A new connection starts with the current size.
	c.mud.got = nil
	c.connect()
	c.mud.write([]byte{bIAC, bDO, bNAWS})
	c.mud.expect(report(25), "size on reconnect")
}
