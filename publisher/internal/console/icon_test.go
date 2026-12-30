package console

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
)

// An app keeps its icon from one release to the next. If this fails, the
// drawing changed: change it back, not the test.
func TestIconsStay(t *testing.T) {
	h := sha256.New()
	for i := range 2000 {
		fmt.Fprintf(h, "%+v\n", newIcon(fmt.Sprintf("app-%d", i)))
	}
	const want = "1878494c461e220ff9d39202b4f605786e8bb2b503c40f872887d3ac86c7e129"
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		t.Fatal(got)
	}
}
