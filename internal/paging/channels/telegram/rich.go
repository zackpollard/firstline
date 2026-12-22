package telegram

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

func stamp(at time.Time, format string) object {
	return object{"type": "date_time", "text": at.UTC().Format("02 Jan 15:04 UTC"), "unix_time": at.Unix(), "date_time_format": format}
}

// paragraphs makes one for each line, because the documentation doesn't say what a line
// break inside a paragraph looks like.
func paragraphs(text string) []object {
	var out []object
	for line := range strings.SplitSeq(text, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, object{"type": "paragraph", "text": line})
		}
	}
	return out
}

func summary(b channels.Block) any {
	switch {
	case b.At.IsZero():
		return b.Summary
	case b.Summary == "":
		return stamp(b.At, "dt")
	}
	return []any{b.Summary + " ", stamp(b.At, "dt")}
}

func details(b channels.Block, content []object) object {
	d := object{"type": "details", "summary": summary(b), "blocks": content}
	if b.Open {
		d["is_open"] = true
	}
	return d
}

func richBlock(b channels.Block) object {
	var parts []any
	if b.Text != "" {
		parts = append(parts, b.Text)
	}
	for _, s := range b.Spans {
		if !s.At.IsZero() {
			parts = append(parts, stamp(s.At, "t"))
		}
		switch {
		case s.Bold:
			parts = append(parts, object{"type": "bold", "text": s.Text})
		case s.Code:
			parts = append(parts, object{"type": "code", "text": s.Text})
		default:
			parts = append(parts, s.Text)
		}
	}
	var children []object
	for _, c := range b.Children {
		children = append(children, richBlock(c))
	}
	switch b.Kind {
	case "heading":
		return object{"type": "heading", "size": 3, "text": parts}
	case "code", "diff":
		pre := object{"type": "pre", "text": b.Text}
		if b.Language != "" {
			pre["language"] = b.Language
		}
		if b.Kind == "diff" {
			return details(b, []object{pre})
		}
		return pre
	case "quote":
		return object{"type": "blockquote", "credit": b.Credit, "blocks": paragraphs(b.Text)}
	case "fold":
		return details(b, children)
	case "list":
		items := []object{}
		for _, c := range children {
			items = append(items, object{"blocks": []object{c}})
		}
		return object{"type": "list", "items": items}
	}
	return object{"type": "paragraph", "text": parts}
}

func blocks(p channels.ChatPost) []object {
	var out []object
	if p.Thinking != "" && p.Kind == "draft" {
		out = append(out, object{"type": "thinking", "text": p.Thinking})
	}
	if p.Title != "" {
		mark := map[string]string{"critical": "🔴 ", "major": "🟠 ", "minor": "🟡 "}[p.State.Severity]
		if p.State.Status == "resolved" {
			mark = "✅ "
		}
		out = append(out, object{"type": "heading", "size": 2, "text": mark + p.Title})
	}
	if p.Kind == "page" || p.Kind == "ack" {
		out = append(out, paragraphs(p.Text)...)
		p.Text = ""
	}
	if !p.Since.IsZero() || p.State.Description != "" {
		line := []any{}
		if p.State.Description != "" {
			line = append(line, p.State.Description)
		}
		if !p.Since.IsZero() {
			if len(line) > 0 {
				line = append(line, " · ")
			}
			line = append(line, "Opened ", stamp(p.Since, "r"))
		}
		out = append(out, object{"type": "paragraph", "text": line})
	}
	if p.Code != "" {
		out = append(out, object{"type": "pre", "text": p.Code})
	}
	if len(p.Facts) > 0 {
		var rows [][]object
		for _, f := range p.Facts {
			var v any = f.Value
			if !f.At.IsZero() {
				parts := []any{stamp(f.At, "dt")}
				if f.Value != "" {
					parts = []any{f.Value + " ", parts[0]}
				}
				if f.After != "" {
					parts = append(parts, f.After)
				}
				v = parts
			}
			rows = append(rows, []object{{"text": f.Label, "align": "left", "valign": "top", "is_header": true}, {"text": v, "align": "left", "valign": "top"}})
		}
		out = append(out, object{"type": "table", "cells": rows, "is_compact": true})
	}
	out = append(out, paragraphs(p.Text)...)
	for _, b := range p.Body {
		out = append(out, richBlock(b))
	}
	return out
}

// Count nested blocks and visible strings, including summaries, dates and credits.
func fits(content []object) bool {
	count, chars := 0, 0
	var walk func(any, int)
	walk = func(v any, d int) {
		switch x := v.(type) {
		case string:
			chars += utf8.RuneCountInString(x)
		case []any:
			for _, i := range x {
				walk(i, d)
			}
		case [][]object:
			count += len(x)
			for _, i := range x {
				walk(i, d)
			}
		case []object:
			for _, i := range x {
				walk(i, d)
			}
		case object:
			if items, ok := x["items"].([]object); ok {
				count += len(items)
			}
			if x["type"] == nil && x["blocks"] != nil {
				d++
			}
			if x["type"] == "bold" || x["type"] == "code" || x["type"] == "date_time" {
				if d >= 16 {
					count = 501
				}
			}
			switch x["type"] {
			case "heading", "paragraph", "table", "details", "list", "blockquote", "pre", "thinking":
				count++
				d++
				if d > 16 {
					count = 501
				}
			}
			for k, i := range x {
				switch k {
				case "text", "summary", "credit", "cells", "items", "blocks":
					walk(i, d)
				}
			}
		}
	}
	walk(content, 0)
	return count > 0 && count <= 500 && chars <= 32768
}
