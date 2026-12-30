package sanitize

import "strings"

type parseState int

const (
	stateNormal parseState = iota
	stateInThink
)

const maxLeadWS = 64

const (
	gateUndecided = iota
	gateHolding
	gateDone
)

// summaryGate handles leading <summary> detection with bounded []byte buffering.
type summaryGate struct {
	state     int
	buf       []byte
	openEnd   int
	overflows int
	closeTag  string
}

var leadingWrapperTags = []string{"<analysis>", "</analysis>", "<summary>", "</summary>"}

func newSummaryGate() *summaryGate { return &summaryGate{} }

func (g *summaryGate) appendChunk(chunk string) {
	g.buf = append(g.buf, chunk...)
}

func (g *summaryGate) takeString() string {
	s := string(g.buf)
	g.buf = g.buf[:0]
	return s
}

func indexASCIIFoldBytes(data []byte, needle string, start int) int {
	if start < 0 {
		start = 0
	}
	if start > len(data) || len(needle) == 0 {
		return -1
	}
	max := len(data) - len(needle)
	for i := start; i <= max; i++ {
		ok := true
		for j := 0; j < len(needle); j++ {
			b := data[i+j]
			c := needle[j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if b != c {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

// contentParser is an incremental parser for a single text field.
type contentParser struct {
	cfg Config

	state            parseState
	buf              string
	leadWS           string
	seenNonWS        bool
	startedReasoning bool
	afterStrip       bool
	afterThinkOpen   bool
	atLineStart      bool
	inFence          bool
	fenceChar        byte
	fenceLen         int

	gate          *summaryGate
	dropField     bool
	stripWrappers bool

	hitTags             map[string]int
	summaryGateStripped int
	removed             int
	routedBytes         int
}

func tagHitName(matched string) string {
	name := strings.TrimSpace(matched)
	name = strings.TrimPrefix(name, "<")
	name = strings.TrimPrefix(name, "/")
	name = strings.TrimSuffix(name, ">")
	return strings.ToLower(name)
}

func (p *contentParser) recordHit(matched string) {
	name := tagHitName(matched)
	if name == "" {
		return
	}
	if p.hitTags == nil {
		p.hitTags = make(map[string]int)
	}
	p.hitTags[name]++
}

func newContentParser(cfg Config) *contentParser {
	p := &contentParser{cfg: cfg, atLineStart: true}
	if cfg.stripSummaryGate {
		p.gate = newSummaryGate()
	}
	return p
}

func (p *contentParser) gateOverflows() int {
	if p.gate == nil {
		return 0
	}
	return p.gate.overflows
}

func (p *contentParser) feed(chunk string) (contentOut, reasoningOut string) {
	if p.dropField || chunk == "" {
		return "", ""
	}
	if p.gate == nil || p.gate.state == gateDone {
		return p.feedInner(chunk)
	}
	return p.feedGate(chunk)
}

func (p *contentParser) feedGate(chunk string) (contentOut, reasoningOut string) {
	g := p.gate
	switch g.state {
	case gateUndecided:
		g.appendChunk(chunk)
		idx := 0
		for idx < len(g.buf) && isASCIIWS(g.buf[idx]) {
			idx++
		}
		if idx == len(g.buf) {
			if len(g.buf) > maxLeadWS {
				buf := g.takeString()
				g.state = gateDone
				return p.feedInner(buf)
			}
			return "", ""
		}
		rest := string(g.buf[idx:])
		if n, pref := matchTags(rest, []string{"<summary>", "<analysis>"}); n > 0 {
			g.state = gateHolding
			g.openEnd = idx + n
			openName := rest[:n]
			g.closeTag = "</" + openName[1:len(openName)-1] + ">"
			if pos := indexASCIIFoldBytes(g.buf, g.closeTag, g.openEnd); pos >= 0 {
				buf := g.takeString()
				g.state = gateDone
				p.stripWrappers = true
				return p.feedInner(buf)
			}
			return "", ""
		} else if pref {
			return "", ""
		}
		buf := g.takeString()
		g.state = gateDone
		return p.feedInner(buf)
	case gateHolding:
		prevLen := len(g.buf)
		g.appendChunk(chunk)
		start := prevLen - len(g.closeTag) + 1
		if start < g.openEnd {
			start = g.openEnd
		}
		if pos := indexASCIIFoldBytes(g.buf, g.closeTag, start); pos >= 0 {
			buf := g.takeString()
			g.state = gateDone
			p.stripWrappers = true
			return p.feedInner(buf)
		}
		if len(g.buf) > p.cfg.maxGateBytes {
			return p.handleGateOverflow()
		}
		return "", ""
	default:
		return p.feedInner(chunk)
	}
}

func (p *contentParser) handleGateOverflow() (string, string) {
	g := p.gate
	g.overflows++
	switch p.cfg.gateOverflow {
	case gateOverflowPass:
		buf := g.takeString()
		g.state = gateDone
		return p.feedInner(buf)
	case gateOverflowDrop:
		g.buf = g.buf[:0]
		g.state = gateDone
		p.dropField = true
		return "", ""
	default:
		rest := string(g.buf[g.openEnd:])
		g.buf = g.buf[:0]
		g.state = gateDone
		p.stripWrappers = true
		p.removed++
		p.summaryGateStripped++
		if p.cfg.trimLeadingWS {
			p.afterStrip = true
		}
		if rest == "" {
			return "", ""
		}
		return p.feedInner(rest)
	}
}

func (p *contentParser) feedInner(chunk string) (contentOut, reasoningOut string) {
	if chunk == "" {
		return "", ""
	}
	data := p.buf + chunk
	p.buf = ""

	var cb, rb strings.Builder
	flushLeadWS := func() {
		if p.leadWS != "" {
			cb.WriteString(p.leadWS)
			p.leadWS = ""
		}
	}
	discardOrFlushLeadWS := func() {
		if p.cfg.trimLeadingWS {
			p.leadWS = ""
		} else {
			flushLeadWS()
		}
	}

	i := 0
	for i < len(data) {
		if p.state == stateInThink {
			rest := data[i:]
			needMore := false
			if n, pref := matchTags(rest, p.cfg.blockCloseTags); n > 0 {
				p.recordHit(rest[:n])
				i += n
				p.removed++
				p.state = stateNormal
				p.afterThinkOpen = false
				p.afterStrip = true
				continue
			} else if pref {
				needMore = true
			}
			if n, pref := matchTags(rest, p.cfg.blockOpenTags); n > 0 {
				p.recordHit(rest[:n])
				i += n
				p.removed++
				continue
			} else if pref {
				needMore = true
			}
			if n, pref := matchTags(rest, p.cfg.strayOpenTags); n > 0 {
				p.recordHit(rest[:n])
				i += n
				p.removed++
				continue
			} else if pref {
				needMore = true
			}
			if n, pref := matchTags(rest, p.cfg.strayCloseTags); n > 0 {
				p.recordHit(rest[:n])
				i += n
				p.removed++
				continue
			} else if pref {
				needMore = true
			}
			if needMore {
				p.buf = rest
				break
			}
			b := data[i]
			if b == '\n' {
				p.atLineStart = true
			} else if b != ' ' && b != '\t' && b != '\r' {
				p.atLineStart = false
			}
			if p.cfg.mode != modeDrop {
				if !(p.afterThinkOpen && !p.startedReasoning && p.cfg.trimLeadingWS && isASCIIWS(b)) {
					p.afterThinkOpen = false
					p.startedReasoning = true
					rb.WriteByte(b)
					p.routedBytes++
				}
			}
			i++
			continue
		}

		b := data[i]
		if !p.seenNonWS && isASCIIWS(b) {
			if p.afterStrip && p.cfg.trimLeadingWS {
				if b == '\n' {
					p.atLineStart = true
				}
				i++
				continue
			}
			if len(p.leadWS) < maxLeadWS {
				p.leadWS += string(b)
				if b == '\n' {
					p.atLineStart = true
				}
				i++
				continue
			}
			flushLeadWS()
			p.seenNonWS = true
		}

		rest := data[i:]
		if p.cfg.respectCodeFences && p.atLineStart && len(rest) > 0 &&
			(rest[0] == '`' || rest[0] == '~') {
			ch := rest[0]
			run := 0
			for run < len(rest) && rest[run] == ch {
				run++
			}
			if !p.inFence {
				if run == len(rest) {
					p.buf = rest
					break
				}
				if run >= 3 {
					flushLeadWS()
					p.seenNonWS = true
					p.afterStrip = false
					p.inFence = true
					p.fenceChar = ch
					p.fenceLen = run
					p.atLineStart = false
					cb.WriteString(rest[:run])
					i += run
					continue
				}
			} else if ch == p.fenceChar {
				if run < p.fenceLen {
					if run == len(rest) {
						p.buf = rest
						break
					}
					flushLeadWS()
					p.afterStrip = false
					p.seenNonWS = true
					cb.WriteString(rest[:run])
					i += run
					p.atLineStart = false
					continue
				}
				j := run
				validClose := false
				invalid := false
				for j < len(rest) {
					c := rest[j]
					if c == '\n' || c == '\r' {
						validClose = true
						break
					}
					if c == ' ' || c == '\t' {
						j++
						continue
					}
					invalid = true
					break
				}
				if !validClose && !invalid {
					p.buf = rest
					break
				}
				flushLeadWS()
				p.afterStrip = false
				p.seenNonWS = true
				cb.WriteString(rest[:run])
				i += run
				p.atLineStart = false
				if validClose {
					p.inFence = false
					p.fenceChar = 0
					p.fenceLen = 0
				}
				continue
			}
		}

		if !p.inFence {
			needMore := false

			if p.stripWrappers {
				if n, pref := matchTags(rest, leadingWrapperTags); n > 0 {
					if !p.seenNonWS {
						discardOrFlushLeadWS()
					}
					p.recordHit(rest[:n])
					i += n
					p.removed++
					p.afterStrip = true
					continue
				} else if pref {
					needMore = true
				}
			}

			if n, pref := matchTags(rest, p.cfg.blockOpenTags); n > 0 {
				if !p.seenNonWS {
					discardOrFlushLeadWS()
				}
				p.recordHit(rest[:n])
				i += n
				p.removed++
				if p.cfg.mode == modeStrip {
					p.afterStrip = true
				} else {
					p.state = stateInThink
					p.afterThinkOpen = true
				}
				continue
			} else if pref {
				needMore = true
			}

			if n, pref := matchTags(rest, p.cfg.strayOpenTags); n > 0 {
				if !p.seenNonWS {
					discardOrFlushLeadWS()
				}
				p.recordHit(rest[:n])
				i += n
				p.removed++
				p.afterStrip = true
				continue
			} else if pref {
				needMore = true
			}

			if n, pref := matchTags(rest, p.cfg.blockCloseTags); n > 0 {
				if !p.seenNonWS {
					discardOrFlushLeadWS()
				}
				p.recordHit(rest[:n])
				i += n
				p.removed++
				p.afterStrip = true
				continue
			} else if pref {
				needMore = true
			}

			if n, pref := matchTags(rest, p.cfg.strayCloseTags); n > 0 {
				if !p.seenNonWS {
					discardOrFlushLeadWS()
				}
				p.recordHit(rest[:n])
				i += n
				p.removed++
				p.afterStrip = true
				continue
			} else if pref {
				needMore = true
			}

			if p.cfg.stripMalformedLeading && !p.seenNonWS {
				if n, pref := matchTags(rest, p.cfg.malformedLeading); n > 0 {
					discardOrFlushLeadWS()
					p.recordHit(rest[:n])
					i += n
					p.removed++
					p.afterStrip = true
					continue
				} else if pref {
					needMore = true
				}
			}

			if needMore {
				p.buf = rest
				break
			}
		}

		flushLeadWS()
		p.afterStrip = false
		p.seenNonWS = true
		cb.WriteByte(b)
		if b == '\n' {
			p.atLineStart = true
		} else if b != ' ' && b != '\t' && b != '\r' {
			p.atLineStart = false
		}
		i++
	}
	return cb.String(), rb.String()
}

func (p *contentParser) flush() (contentOut, reasoningOut string) {
	if p.dropField {
		return "", ""
	}
	if p.gate != nil {
		g := p.gate
		switch g.state {
		case gateUndecided:
			buf := g.takeString()
			g.state = gateDone
			var c, r string
			if buf != "" {
				c, r = p.feedInner(buf)
			}
			c2, r2 := p.flushInner()
			return c + c2, r + r2
		case gateHolding:
			switch p.cfg.gateOverflow {
			case gateOverflowPass:
				buf := g.takeString()
				g.state = gateDone
				c, r := p.feedInner(buf)
				c2, r2 := p.flushInner()
				return c + c2, r + r2
			case gateOverflowDrop:
				g.buf = g.buf[:0]
				g.state = gateDone
				p.dropField = true
				return "", ""
			default:
				var rest string
				if g.openEnd < len(g.buf) {
					rest = string(g.buf[g.openEnd:])
				}
				g.buf = g.buf[:0]
				g.state = gateDone
				p.stripWrappers = true
				p.removed++
				p.summaryGateStripped++
				if p.cfg.trimLeadingWS {
					p.afterStrip = true
				}
				var c, r string
				if rest != "" {
					c, r = p.feedInner(rest)
				}
				c2, r2 := p.flushInner()
				return c + c2, r + r2
			}
		}
	}
	return p.flushInner()
}

func (p *contentParser) flushInner() (contentOut, reasoningOut string) {
	var cb, rb strings.Builder
	if p.leadWS != "" {
		if !p.afterStrip || !p.cfg.trimLeadingWS {
			cb.WriteString(p.leadWS)
		}
		p.leadWS = ""
	}
	if p.buf != "" {
		if p.state == stateInThink {
			if p.cfg.mode != modeDrop {
				rb.WriteString(p.buf)
				p.routedBytes += len(p.buf)
			}
		} else {
			cb.WriteString(p.buf)
		}
		p.buf = ""
	}
	return cb.String(), rb.String()
}
