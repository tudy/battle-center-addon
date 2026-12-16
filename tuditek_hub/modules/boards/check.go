package boards

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

// The field rules of contract/boards/README.md "Data", run by POST /v1/changes on what devices send (422 on a break).
// Cells are checked in batchRule, because they depend on columns that the same batch may add, change or delete.
// shortcut: slug uniqueness, "slug never changes" and column names unique in a board are not checked here; the
// hub's own calls keep them. Upgrade if an app starts writing boards or columns straight to the change log.
func init() {
	sync.Check("boards", checkBoard)
	sync.Check("board_columns", checkColumnRec)
	sync.Check("board_rows", checkRow)
	sync.Before(batchRule)
}

func checkBoard(data json.RawMessage) error {
	var b boardRec
	if err := json.Unmarshal(data, &b); err != nil {
		return err
	}
	if err := checkName(b.Name); err != nil {
		return err
	}
	if !contains([]string{"data", "page"}, b.Kind) {
		return fmt.Errorf("kind must be data or page")
	}
	if !contains([]string{"table", "list", "kanban"}, b.View) {
		return fmt.Errorf("view must be table, list or kanban")
	}
	if b.View == "kanban" && b.GroupBy == nil {
		return fmt.Errorf("a kanban view needs groupBy")
	}
	if b.SortBy != nil && !contains([]string{"asc", "desc"}, b.SortBy.Dir) {
		return fmt.Errorf("sortBy dir must be asc or desc")
	}
	if r := b.Refresh; r != nil && (r.Script == "" || r.EveryMinutes < 15 || r.EveryMinutes > 10080) {
		return fmt.Errorf("refresh needs a script and everyMinutes 15 to 10080")
	}
	return nil
}

func checkColumnRec(data json.RawMessage) error {
	var c colRec
	if err := json.Unmarshal(data, &c); err != nil {
		return err
	}
	if c.BoardID == "" {
		return fmt.Errorf("a column needs a boardId")
	}
	if c.Order < 0 {
		return fmt.Errorf("column order must be 0 or more")
	}
	return checkColumn(c.Column)
}

func checkRow(data json.RawMessage) error {
	var r rowRec
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	if r.BoardID == "" {
		return fmt.Errorf("a row needs a boardId")
	}
	if !contains([]string{"hand", "paste", "refresh", "share"}, r.Source) {
		return fmt.Errorf("source must be hand, paste, refresh or share")
	}
	if r.Untrusted != (r.Source == "refresh" || r.Source == "share") {
		return fmt.Errorf("untrusted must be true exactly when source is refresh or share")
	}
	return nil
}

// batchRule refuses board_status from a device, drops a deleted column's key from every row of its board (the
// batch's own rows and the stored ones), and checks every row cell in the batch with ParseCell (rule 4).
func batchRule(s *store.Store, batch []store.Change) ([]store.Change, error) {
	touches := false
	for _, c := range batch {
		switch c.Table {
		case "board_status":
			return nil, errors.New("board_status: written only by the hub")
		case "board_columns", "board_rows":
			touches = true
		}
	}
	if !touches {
		return batch, nil
	}
	stored, err := s.Latest("board_columns")
	if err != nil {
		return nil, err
	}
	// cols: board id -> column id -> column, as it stands after this batch.
	cols := map[string]map[string]Column{}
	put := func(c colRec) {
		if cols[c.BoardID] == nil {
			cols[c.BoardID] = map[string]Column{}
		}
		cols[c.BoardID][c.ID] = c.Column
	}
	boardOf := map[string]string{} // column id -> board id, for deletes whose data carries none
	for _, c := range stored {
		var rec colRec
		if json.Unmarshal(c.Data, &rec) != nil {
			continue
		}
		boardOf[c.ID] = rec.BoardID
		if !c.Deleted {
			rec.ID = c.ID
			put(rec)
		}
	}
	dropped := map[string]map[string]bool{} // board id -> deleted column ids
	for _, c := range batch {
		if c.Table != "board_columns" {
			continue
		}
		var rec colRec
		_ = json.Unmarshal(c.Data, &rec)
		if rec.BoardID == "" {
			rec.BoardID = boardOf[c.ID]
		}
		rec.ID = c.ID
		if !c.Deleted {
			put(rec)
			continue
		}
		delete(cols[rec.BoardID], c.ID)
		if dropped[rec.BoardID] == nil {
			dropped[rec.BoardID] = map[string]bool{}
		}
		dropped[rec.BoardID][c.ID] = true
	}

	inBatch := map[string]int64{} // row id -> updatedAt of its change in this batch
	for i, c := range batch {
		if c.Table != "board_rows" || c.Deleted {
			continue
		}
		inBatch[c.ID] = c.UpdatedAt
		var r rowRec
		if err := json.Unmarshal(c.Data, &r); err != nil {
			return nil, fmt.Errorf("board_rows %s: %w", c.ID, err)
		}
		if d, ok := stripCells(c.Data, dropped[r.BoardID]); ok {
			batch[i].Data = d
			_ = json.Unmarshal(d, &r)
		}
		list := []Column{}
		for _, col := range cols[r.BoardID] {
			list = append(list, col)
		}
		if err := ValidateCells(list, r.Cells); err != nil {
			return nil, fmt.Errorf("board_rows %s: %w", c.ID, err)
		}
	}
	if len(dropped) == 0 {
		return batch, nil
	}
	rows, err := s.Latest("board_rows")
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	for _, c := range rows {
		if at, ok := inBatch[c.ID]; c.Deleted || ok && at >= c.UpdatedAt { // the batch's own newer copy wins
			continue
		}
		var r rowRec
		if json.Unmarshal(c.Data, &r) != nil {
			continue
		}
		if d, ok := stripCells(c.Data, dropped[r.BoardID]); ok {
			batch = append(batch, store.Change{Table: "board_rows", ID: c.ID, UpdatedAt: now, DeviceID: "hub", Data: d})
		}
	}
	return batch, nil
}

// stripCells is data with the keys of gone removed from its cells, and whether any was there.
// It works on the raw object so fields this module does not know are kept.
func stripCells(data json.RawMessage, gone map[string]bool) (json.RawMessage, bool) {
	if len(gone) == 0 {
		return data, false
	}
	var m map[string]json.RawMessage
	var cells map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || json.Unmarshal(m["cells"], &cells) != nil {
		return data, false
	}
	hit := false
	for k := range gone {
		if _, ok := cells[k]; ok {
			delete(cells, k)
			hit = true
		}
	}
	if !hit {
		return data, false
	}
	m["cells"], _ = json.Marshal(cells)
	out, err := json.Marshal(m)
	return out, err == nil
}
