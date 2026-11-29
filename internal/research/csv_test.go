package research

import (
	"strings"
	"testing"
)

func TestLoadCandlesCSV(t *testing.T) {
	good := "timestamp,open,high,low,close,volume\n2025-01-01T00:00:00Z,100,101,99,100.5,10\n1735693200000,100.5,102,100,101,12\n"
	c, err := LoadCandlesCSV(strings.NewReader(good))
	if err != nil || len(c) != 2 || c[1].Close != 101 || c[1].Timestamp.Hour() != 1 {
		t.Fatalf("%+v %v", c, err)
	}
	bad := map[string]string{
		"duplicate time": "2025-01-01T00:00:00Z,1,1,1,1\n2025-01-01T00:00:00Z,1,1,1,1\n",
		"high below":     "2025-01-01T00:00:00Z,100,99,98,100\n",
		"nan":            "2025-01-01T00:00:00Z,NaN,1,1,1\n",
		"columns":        "2025-01-01T00:00:00Z,1,1\n",
		"time":           "yesterday,1,1,1,1\n",
		"empty":          "timestamp,open,high,low,close\n",
		"negative vol":   "2025-01-01T00:00:00Z,1,1,1,1,-5\n",
	}
	for name, in := range bad {
		if _, err := LoadCandlesCSV(strings.NewReader(in)); err == nil {
			t.Errorf("%s: must be rejected", name)
		}
	}
}
