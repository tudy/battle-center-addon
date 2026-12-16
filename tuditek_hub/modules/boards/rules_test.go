package boards

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// suite mirrors contract/boards/cases.json. Expected values are compared as generic JSON, so a case
// reads the same whatever Go type its result has.
type suite struct {
	Templates []Template `json:"templates"`
	SlugOf    []struct {
		Name   string   `json:"name"`
		Taken  []string `json:"taken"`
		Expect any      `json:"expect"`
	} `json:"slugOf"`
	SplitPaste []struct {
		Name   string `json:"name"`
		Text   string `json:"text"`
		Expect any    `json:"expect"`
	} `json:"splitPaste"`
	GuessType []struct {
		Name   string   `json:"name"`
		Values []string `json:"values"`
		Expect any      `json:"expect"`
	} `json:"guessType"`
	ParseCell []struct {
		Name   string `json:"name"`
		Type   string `json:"type"`
		Raw    any    `json:"raw"`
		Column Column `json:"column"`
		Expect any    `json:"expect"`
	} `json:"parseCell"`
	ShowCell []struct {
		Name   string `json:"name"`
		Type   string `json:"type"`
		Value  any    `json:"value"`
		Column Column `json:"column"`
		Today  string `json:"today"`
		Expect any    `json:"expect"`
	} `json:"showCell"`
	SortRows []struct {
		Name   string  `json:"name"`
		Column *Column `json:"column"`
		Dir    string  `json:"dir"`
		Rows   []Row   `json:"rows"`
		Expect any     `json:"expect"`
	} `json:"sortRows"`
	GroupRows []struct {
		Name   string `json:"name"`
		Column Column `json:"column"`
		Rows   []Row  `json:"rows"`
		Expect any    `json:"expect"`
	} `json:"groupRows"`
	RefreshDue []struct {
		Name   string  `json:"name"`
		Board  Board   `json:"board"`
		Status *Status `json:"status"`
		Now    int64   `json:"now"`
		Expect any     `json:"expect"`
	} `json:"refreshDue"`
	RefreshState []struct {
		Name   string  `json:"name"`
		Board  Board   `json:"board"`
		Status *Status `json:"status"`
		Now    int64   `json:"now"`
		Expect any     `json:"expect"`
	} `json:"refreshState"`
	MergeRefresh []struct {
		Name    string   `json:"name"`
		Columns []Column `json:"columns"`
		Rows    []Row    `json:"rows"`
		Output  Output   `json:"output"`
		Expect  any      `json:"expect"`
	} `json:"mergeRefresh"`
	RefreshItem []struct {
		Name   string `json:"name"`
		Board  Board  `json:"board"`
		OK     bool   `json:"ok"`
		Expect any    `json:"expect"`
	} `json:"refreshItem"`
}

func loadSuite(t *testing.T) suite {
	t.Helper()
	raw, err := os.ReadFile("../../contract/boards/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var s suite
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// same fails the test unless got and want are the same JSON value.
func same(t *testing.T, got, want any) {
	t.Helper()
	g, w := jsonValue(t, got), jsonValue(t, want)
	if !reflect.DeepEqual(g, w) {
		t.Errorf("got %v, want %v", g, w)
	}
}

func jsonValue(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestContractCases(t *testing.T) {
	s := loadSuite(t)

	t.Run("templates", func(t *testing.T) { same(t, Templates, s.Templates) })

	for _, c := range s.SlugOf {
		t.Run("slugOf "+c.Name, func(t *testing.T) { same(t, SlugOf(c.Name, c.Taken), c.Expect) })
	}

	for _, c := range s.SplitPaste {
		t.Run("splitPaste "+c.Name, func(t *testing.T) {
			p := SplitPaste(c.Text)
			same(t, map[string]any{"format": p.Format, "header": p.Header, "names": p.Names, "cells": p.Cells}, c.Expect)
		})
	}

	for _, c := range s.GuessType {
		t.Run("guessType "+c.Name, func(t *testing.T) {
			g := GuessType(c.Values)
			got := map[string]any{"type": g.Type}
			if g.Choices != nil {
				got["choices"] = g.Choices
			}
			same(t, got, c.Expect)
		})
	}

	for _, c := range s.ParseCell {
		t.Run("parseCell "+c.Name, func(t *testing.T) {
			v, err := ParseCell(c.Type, c.Raw, c.Column)
			got := map[string]any{"value": v}
			if err != nil {
				got = map[string]any{"error": err.Error()}
			}
			same(t, got, c.Expect)
		})
	}

	for _, c := range s.ShowCell {
		t.Run("showCell "+c.Name, func(t *testing.T) {
			same(t, ShowCell(c.Type, c.Value, c.Column, c.Today), c.Expect)
		})
	}

	for _, c := range s.SortRows {
		t.Run("sortRows "+c.Name, func(t *testing.T) {
			ids := []string{}
			for _, r := range SortRows(c.Rows, c.Column, c.Dir) {
				ids = append(ids, r.ID)
			}
			same(t, ids, c.Expect)
		})
	}

	for _, c := range s.GroupRows {
		t.Run("groupRows "+c.Name, func(t *testing.T) {
			lanes := [][]any{}
			for _, l := range GroupRows(c.Rows, c.Column) {
				ids := []string{}
				for _, r := range l.Rows {
					ids = append(ids, r.ID)
				}
				lanes = append(lanes, []any{l.Lane, ids})
			}
			same(t, lanes, c.Expect)
		})
	}

	for _, c := range s.RefreshDue {
		t.Run("refreshDue "+c.Name, func(t *testing.T) { same(t, RefreshDue(c.Board, c.Status, c.Now), c.Expect) })
	}

	for _, c := range s.RefreshState {
		t.Run("refreshState "+c.Name, func(t *testing.T) { same(t, RefreshState(c.Board, c.Status, c.Now), c.Expect) })
	}

	for _, c := range s.MergeRefresh {
		t.Run("mergeRefresh "+c.Name, func(t *testing.T) {
			r, err := MergeRefresh(c.Rows, c.Output, c.Columns)
			if err != nil {
				same(t, map[string]any{"error": err.Error()}, c.Expect)
				return
			}
			keys := []string{}
			cells := map[string]any{}
			for _, row := range r.Rows {
				k := row.ID
				if row.Key != nil {
					k = *row.Key
				}
				keys = append(keys, k)
				cells[k] = row.Cells
			}
			same(t, map[string]any{"keys": keys, "cells": cells, "added": r.Added, "updated": r.Updated, "removed": r.Removed}, c.Expect)
		})
	}

	for _, c := range s.RefreshItem {
		t.Run("refreshItem "+c.Name, func(t *testing.T) { same(t, RefreshItem(c.Board, c.OK), c.Expect) })
	}
}

func TestLimitsAndMove(t *testing.T) {
	if MaxColumns != 50 || MaxRows != 5000 || MaxTextChars != 2000 {
		t.Fatal("limits changed; the README's Limits say 50 columns, 5000 rows, 2000 characters")
	}
	moved := MoveToLane(Row{ID: "a", Cells: map[string]any{"s": "Ordered"}}, Column{ID: "s", Type: "choice"}, "None")
	if moved.Cells["s"] != nil {
		t.Fatalf("moving to None should clear the cell, got %v", moved.Cells["s"])
	}
}
