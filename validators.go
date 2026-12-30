package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var nameRe = regexp.MustCompile(`^[\p{L} -]+$`)

func isValidName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	if !nameRe.MatchString(s) {
		return false
	}
	trimmed := s
	for len(trimmed) > 0 && (trimmed[0] == ' ' || trimmed[0] == '-') {
		trimmed = trimmed[1:]
	}
	for len(trimmed) > 0 && (trimmed[len(trimmed)-1] == ' ' || trimmed[len(trimmed)-1] == '-') {
		trimmed = trimmed[:len(trimmed)-1]
	}
	return trimmed != ""
}

func parseHHMM(s string) (int, bool) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, false
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func formatHHMM(minutes int) string {
	minutes %= 24 * 60
	if minutes < 0 {
		minutes += 24 * 60
	}
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

func endTimeStr(start string, durationMinutes int64) string {
	startMin, ok := parseHHMM(start)
	if !ok {
		return ""
	}
	return formatHHMM(startMin + int(durationMinutes))
}

func normalizeHHMM(s string) (string, bool) {
	minutes, ok := parseHHMM(s)
	if !ok {
		return "", false
	}
	return formatHHMM(minutes), true
}

func monthFromWorkDate(s string) string {
	if len(s) >= 7 && s[4] == '-' {
		return s[:7]
	}
	return ""
}
