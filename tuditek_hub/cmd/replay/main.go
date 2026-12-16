// Command replay runs the house rules over one day of the house recording and prints each post and clear.
//
//	go run ./cmd/replay -day /data/replay/2026-12-15.jsonl
//	go run ./cmd/replay -day FILE -compare OLDBIN   # prints only the lines the two binaries disagree on
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/tudy/tuditek-hub/modules/home"
)

func main() {
	day := flag.String("day", "", "a day file of the recording (contract/home, The recording)")
	old := flag.String("compare", "", "an older replay binary: print only the lines that differ from its output")
	flag.Parse()
	if *day == "" {
		fmt.Fprintln(os.Stderr, "usage: replay -day FILE [-compare OLDBIN]")
		os.Exit(2)
	}
	lines, err := render(*day)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *old == "" {
		for _, l := range lines {
			fmt.Println(l)
		}
		return
	}
	prev, err := exec.Command(*old, "-day", *day).Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "compare:", err)
		os.Exit(1)
	}
	for _, d := range diff(strings.Split(strings.TrimSpace(string(prev)), "\n"), lines) {
		fmt.Println(d)
	}
}

// render replays the file and formats each post or clear as "HH:MM post home:air" or "HH:MM clear home:air".
func render(path string) ([]string, error) {
	recs, locals, err := load(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range home.Replay(recs) {
		if r.Post != "" {
			out = append(out, fmt.Sprintf("%s post home:%s", locals[r.T], r.Post))
		} else {
			out = append(out, fmt.Sprintf("%s clear home:%s", locals[r.T], r.Clear))
		}
	}
	return out, nil
}

// load reads one JSON line per event and returns the events and each time's local HH:MM.
func load(path string) ([]home.Rec, map[int64]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	var recs []home.Rec
	locals := map[int64]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20) // a snapshot line can be long
	for n := 1; sc.Scan(); n++ {
		var r home.Rec
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, nil, fmt.Errorf("%s line %d: %v", path, n, err)
		}
		recs = append(recs, r)
		locals[r.T] = r.Local
	}
	return recs, locals, sc.Err()
}

// diff returns the lines only in a ("-") or only in b ("+"), in order.
func diff(a, b []string) []string {
	inA, inB := map[string]int{}, map[string]int{}
	for _, l := range a {
		inA[l]++
	}
	for _, l := range b {
		inB[l]++
	}
	var out []string
	for _, l := range a {
		if inB[l] < inA[l] {
			out = append(out, "- "+l)
		}
	}
	for _, l := range b {
		if inA[l] < inB[l] {
			out = append(out, "+ "+l)
		}
	}
	return out
}
