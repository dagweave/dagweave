package api

import (
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Every palette the app paints text with, held to WCAG AA.
//
// It finds palettes rather than naming them: .auth-screen in App.css is a third
// palette, scoped to the sign-in screen, and a gate that only knew about :root and
// the dark block would say nothing about it. Any rule that defines both a text
// token and a surface token is a palette and gets checked.
//
// Weaker than a check that renders in Chromium, since the number that finally
// matters is what the browser paints after the cascade.
var paletteFiles = []string{"../web/src/index.css", "../web/src/App.css"}

// AA wants 4.5:1 for body text and only relaxes to 3:1 at 24px, or 18.66px bold.
// --fs-xs is 11px and --fs-sm is 12px, so nothing these paint gets the relaxation.
const aaFloor = 4.5

var (
	ruleRe  = regexp.MustCompile(`(?m)^([^{}\n][^{}]*)\{([^{}]*)\}`)
	tokenRe = regexp.MustCompile(`--([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})\s*;`)
)

// --brand is absent: it paints .brand-logo, a mark rather than text,
// and marks answer to the 3:1 non-text floor instead.
var textTokens = []string{"text", "text-muted", "text-faint", "accent", "accent-hover"}
var surfaceTokens = []string{"bg", "surface", "surface-2", "surface-3"}

func channel(c float64) float64 {
	if c <= 0.03928 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	v, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil {
		t.Fatalf("%s is not a hex colour: %v", hex, err)
	}
	r := channel(float64((v>>16)&0xff) / 255)
	g := channel(float64((v>>8)&0xff) / 255)
	b := channel(float64(v&0xff) / 255)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func contrast(t *testing.T, fg, bg string) float64 {
	hi, lo := luminance(t, fg), luminance(t, bg)
	if hi < lo {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

func TestEveryPaletteClearsAAOnEverySurfaceItPaintsOn(t *testing.T) {
	palettes := 0
	for _, file := range paletteFiles {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, rule := range ruleRe.FindAllStringSubmatch(string(raw), -1) {
			tokens := map[string]string{}
			for _, m := range tokenRe.FindAllStringSubmatch(rule[2], -1) {
				tokens[m[1]] = m[2]
			}
			pairs := [][2]string{}
			for _, fg := range textTokens {
				for _, bg := range surfaceTokens {
					if tokens[fg] != "" && tokens[bg] != "" {
						pairs = append(pairs, [2]string{fg, bg})
					}
				}
			}
			if len(pairs) == 0 {
				continue // not a palette: it defines no text token over a surface of its own
			}
			palettes++
			where := strings.TrimSpace(strings.ReplaceAll(rule[1], "\n", " "))
			for _, p := range pairs {
				fg, bg := p[0], p[1]
				if r := contrast(t, tokens[fg], tokens[bg]); r < aaFloor {
					t.Errorf("%s %s: --%s %s on --%s %s is %.3f:1, under the %.1f:1 AA floor, and these paint 11px and 12px text",
						file, where, fg, tokens[fg], bg, tokens[bg], r, aaFloor)
				}
			}
		}
	}
	// Three today: :root, [data-theme="dark"], and .auth-screen. Fewer means the
	// parse stopped seeing them and this checked less than it looks like it did.
	if palettes < 3 {
		t.Fatalf("found %d palettes across %v, want at least the three that exist; nothing was compared", palettes, paletteFiles)
	}
	t.Logf("checked %d palettes across %d files", palettes, len(paletteFiles))
}
