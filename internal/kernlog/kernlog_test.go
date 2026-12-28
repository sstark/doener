package kernlog

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	var log strings.Builder
	for i, m := range []string{
		"sr 3:0:0:0: [sr0] tag#25 FAILED Result: hostbyte=DID_OK driverbyte=DRIVER_OK cmd_age=5s",
		"sr 3:0:0:0: [sr0] tag#25 Sense Key : Medium Error [current] ",
		"sr 3:0:0:0: [sr0] tag#25 Add. Sense: L-EC uncorrectable error",
		"sr 3:0:0:0: [sr0] tag#25 CDB: Read(10) 28 00 01 01 10 80 00 00 40 00",
		"critical medium error, dev sr0, sector 67387904 op 0x0:(READ) flags 0x800 phys_seg 32 prio class 2",
		"sr 3:0:0:0: [sr0] tag#19 Sense Key : Hardware Error [current] ",
		"sr 3:0:0:0: [sr0] tag#19 Add. Sense: Timeout on logical unit",
		"sr 3:0:0:0: [sr0] tag#19 CDB: Read(10) 28 00 00 6a 18 80 00 00 03 00",
		"critical target error, dev sr0, sector 27812352 op 0x0:(READ) flags 0x800 phys_seg 2 prio class 2",
		// The tray is open.
		"sr 3:0:0:0: [sr0] tag#25 Sense Key : Not Ready [current] ",
		"sr 3:0:0:0: [sr0] tag#25 CDB: Read(10) 28 00 00 00 00 00 00 00 02 00",
		// another drive
		"sr 4:0:0:0: [sr1] tag#3 Sense Key : Medium Error [current] ",
		"sr 4:0:0:0: [sr1] tag#3 CDB: Read(10) 28 00 00 00 00 10 00 00 02 00",
	} {
		fmt.Fprintf(&log, `{"MESSAGE":%q,"__REALTIME_TIMESTAMP":"%d"}`+"\n", m, 1798418002000000+i*1000000)
	}
	log.WriteString(`{"MESSAGE":[1,2],"__REALTIME_TIMESTAMP":"1"}` + "\nnonsense\n")
	got := Parse([]byte(log.String()), "sr0")
	if len(got) != 2 || got[1].Pos != 0x6a1880*2048 || got[0].Pos != 0x01011080*2048 || !got[0].At.Equal(time.Unix(1798418005, 0)) {
		t.Error(got)
	}
}
