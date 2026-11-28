package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var nameRe = regexp.MustCompile(`^[\p{L}\s-]+$`)

func isValidName(s string) bool {
	if s == "" {
		return false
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

func normalizeHHMM(s string) (string, bool) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return "", false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return "", false
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return "", false
	}
	return fmt.Sprintf("%02d:%02d", h, m), true
}