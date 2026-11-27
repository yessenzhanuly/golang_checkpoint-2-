package password

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Rule interface {
	Name() string
	Points() int

	Blocking() bool
	Passes(password string) bool
}

type funcRule struct {
	name     string
	points   int
	blocking bool
	check    func(password string) bool
}

func (r funcRule) Name() string                { return r.name }
func (r funcRule) Points() int                 { return r.points }
func (r funcRule) Blocking() bool              { return r.blocking }
func (r funcRule) Passes(password string) bool { return r.check(password) }

func MinLength(n, points int) Rule {
	return funcRule{
		name:   fmt.Sprintf("at least %d characters", n),
		points: points,
		check:  func(p string) bool { return utf8.RuneCountInString(p) >= n },
	}
}

func RequireLower(points int) Rule {
	return funcRule{"a lowercase letter", points, false, func(p string) bool { return anyRune(p, unicode.IsLower) }}
}

func RequireUpper(points int) Rule {
	return funcRule{"an uppercase letter", points, false, func(p string) bool { return anyRune(p, unicode.IsUpper) }}
}

func RequireDigit(points int) Rule {
	return funcRule{"a digit", points, false, func(p string) bool { return anyRune(p, unicode.IsDigit) }}
}

func RequireSymbol(points int) Rule {
	return funcRule{"a symbol or punctuation mark", points, false, func(p string) bool {
		return anyRune(p, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) })
	}}
}

func NoTripleRepeat(points int) Rule {
	return funcRule{"no character repeated 3 or more times in a row", points, false, func(p string) bool {
		var prev rune
		run := 0
		for _, r := range p {
			if run > 0 && r == prev {
				run++
			} else {
				prev, run = r, 1
			}
			if run >= 3 {
				return false
			}
		}
		return true
	}}
}

var commonPasswords = map[string]struct{}{
	"password": {}, "password1": {}, "password123": {}, "123456": {},
	"123456789": {}, "12345678": {}, "111111": {}, "qwerty": {},
	"qwerty123": {}, "abc123": {}, "letmein": {}, "welcome": {},
	"admin": {}, "iloveyou": {},
}

func NotCommon(points int) Rule {
	return funcRule{"not a commonly used password", points, true, func(p string) bool {
		_, found := commonPasswords[strings.ToLower(p)]
		return !found
	}}
}

func DefaultRules() []Rule {
	return []Rule{
		MinLength(8, 20),
		MinLength(12, 15),
		RequireLower(10),
		RequireUpper(10),
		RequireDigit(10),
		RequireSymbol(15),
		NoTripleRepeat(10),
		NotCommon(10),
	}
}

func anyRune(s string, f func(rune) bool) bool {
	for _, r := range s {
		if f(r) {
			return true
		}
	}
	return false
}
