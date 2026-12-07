package service

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	MaxTitleLength = 120    // thread titles, conversation subjects
	MaxBodyLength  = 20_000 // thread bodies, replies, conversation messages
	MaxBioLength   = 1000   // a member's bio
)

var (
	ErrTitleTooLong = fmt.Errorf("titles are limited to %d characters", MaxTitleLength)
	ErrBodyTooLong  = fmt.Errorf("posts are limited to %d characters", MaxBodyLength)
	ErrBioTooLong   = fmt.Errorf("bios are limited to %d characters", MaxBioLength)
)

// ValidateTitle checks a thread title or conversation subject.
func ValidateTitle(title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return ErrEmptyThreadTitle
	}
	if utf8.RuneCountInString(title) > MaxTitleLength {
		return ErrTitleTooLong
	}
	return nil
}

func validateBody(body string) error {
	if utf8.RuneCountInString(body) > MaxBodyLength {
		return ErrBodyTooLong
	}
	return nil
}
