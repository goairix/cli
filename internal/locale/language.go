// Package locale selects human-readable text for one CLI invocation.
package locale

import (
	"context"
	"fmt"
	"slices"
)

type Language string

const (
	English Language = "en"
	Chinese Language = "zh"
)

func (l Language) Text(en, zh string) string {
	if l == Chinese {
		return zh
	}
	return en
}

// Message carries a human-facing note until the CLI renders it.
type Message struct {
	En, Zh string
}

func (m Message) In(lang Language) string {
	return lang.Text(m.En, m.Zh)
}

// inputError retains both renderings until the command knows the user's language.
type inputError struct{ en, zh error }

func (e *inputError) Error() string { return e.en.Error() }

func (e *inputError) Unwrap() error { return e.en }

func Errorf(en, zh string, args ...any) error {
	english := fmt.Errorf(en, args...)
	args = slices.Clone(args)
	for i, arg := range args {
		if err, ok := arg.(error); ok {
			args[i] = Chinese.Localize(err)
		}
	}
	return &inputError{en: english, zh: fmt.Errorf(zh, args...)}
}

// displayError changes only what the user sees; errors.Is and errors.As retain the original chain.
type displayError struct {
	text  string
	cause error
}

func (e *displayError) Error() string { return e.text }

func (e *displayError) Unwrap() error { return e.cause }

// Localize only replaces a complete bilingual error. Opaque wrappers and joined
// errors may contain additional diagnostics that must reach the caller.
func (l Language) Localize(err error) error {
	if l == Chinese {
		if e, ok := err.(*inputError); ok {
			return &displayError{text: e.zh.Error(), cause: err}
		}
		if err == context.Canceled {
			return &displayError{text: "操作已取消", cause: err}
		}
	}
	return err
}
