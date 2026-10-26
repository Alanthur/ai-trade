package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func buildSignalsNotes(dir string, day time.Time, loc *time.Location) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	if loc == nil {
		loc = time.Local
	}
	date := day.In(loc).Format("2006-01-02")
	var b strings.Builder

	if rows := readJSONL(filepath.Join(dir, "steering-"+date+".jsonl")); len(rows) > 0 {
		fmt.Fprintf(&b, "### Steering（%d 条）\n\n", len(rows))
		limit := len(rows)
		start := 0
		if limit > 8 {
			start = limit - 8
		}
		for _, raw := range rows[start:] {
			var d map[string]any
			if err := json.Unmarshal(raw, &d); err != nil {
				continue
			}
			fmt.Fprintf(&b, "- bias=`%v` aligned=`%v` size_mult=`%v` news=`%v` poly=`%v` reasons=`%v`\n",
				d["bias"], d["aligned"], d["size_multiplier"], d["news_tag"], d["poly_tag"], d["reasons"])
			if tn, ok := d["top_news"].([]any); ok && len(tn) > 0 {
				fmt.Fprintf(&b, "  - news: %v\n", tn[0])
			}
			if tm, ok := d["top_markets"].([]any); ok && len(tm) > 0 {
				fmt.Fprintf(&b, "  - market: %v\n", tm[0])
			}
		}
		b.WriteString("\n")
	}

	if rows := readJSONL(filepath.Join(dir, "news-"+date+".jsonl")); len(rows) > 0 {
		last := rows[len(rows)-1]
		var batch map[string]any
		_ = json.Unmarshal(last, &batch)
		fmt.Fprintf(&b, "### News 批次\n\n- 当日写入 %d 批；末批 count=`%v`\n", len(rows), batch["count"])
		if items, ok := batch["items"].([]any); ok {
			n := len(items)
			if n > 5 {
				n = 5
			}
			for i := 0; i < n; i++ {
				it, _ := items[i].(map[string]any)
				fmt.Fprintf(&b, "  - %v [%v]\n", it["headline"], it["sentiment"])
			}
		}
		b.WriteString("\n")
	}

	if rows := readJSONL(filepath.Join(dir, "polymarket-"+date+".jsonl")); len(rows) > 0 {
		last := rows[len(rows)-1]
		var batch map[string]any
		_ = json.Unmarshal(last, &batch)
		fmt.Fprintf(&b, "### Polymarket 批次\n\n- 当日写入 %d 批；末批 count=`%v`\n", len(rows), batch["count"])
		if markets, ok := batch["markets"].([]any); ok {
			n := len(markets)
			if n > 5 {
				n = 5
			}
			for i := 0; i < n; i++ {
				m, _ := markets[i].(map[string]any)
				fmt.Fprintf(&b, "  - %v yes=`%v` vol=`%v`\n", m["title"], m["yes_price"], m["volume"])
			}
		}
		b.WriteString("\n")
	}

	return strings.TrimSpace(b.String())
}

func readJSONL(path string) []json.RawMessage {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return out
		}
		out = append(out, raw)
	}
	return out
}
