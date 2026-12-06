package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/muesli/cancelreader"
	"golang.org/x/term"

	"github.com/goairix/cli/internal/locale"
)

// newPromptReader shares one editor across questions so pasted answers stay buffered.
func newPromptReader(ctx context.Context, lang locale.Language, in io.Reader, out io.Writer) func(string) (string, error) {
	input, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(input.Fd())) {
		reader := bufio.NewReader(in)
		return func(label string) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", lang.Localize(err)
			}
			if _, err := fmt.Fprint(out, label); err != nil {
				return "", err
			}
			return reader.ReadString('\n')
		}
	}

	display, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(display.Fd())) {
		display = os.Stderr
	}
	stream := struct {
		io.Reader
		io.Writer
	}{Writer: display}
	visible := term.IsTerminal(int(display.Fd()))
	if !visible {
		stream.Writer = io.Discard
	}
	editor := term.NewTerminal(&stream, "")
	return func(label string) (line string, err error) {
		if err := ctx.Err(); err != nil {
			return "", lang.Localize(err)
		}
		fd := int(input.Fd())
		state, err := term.MakeRaw(fd)
		if err != nil {
			return "", err
		}
		defer func() { err = errors.Join(err, term.Restore(fd, state)) }()

		reader, err := cancelreader.NewReader(input)
		if err != nil {
			return "", err
		}
		stream.Reader = reader
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			reader.Cancel()
			close(done)
		})
		defer func() {
			if !stop() {
				<-done
			}
			err = errors.Join(err, reader.Close())
		}()

		if width, height, sizeErr := term.GetSize(int(display.Fd())); sizeErr == nil && width > 0 {
			if err := editor.SetSize(width, height); err != nil {
				return "", err
			}
		}
		if !visible {
			if _, err := fmt.Fprint(out, label); err != nil {
				return "", err
			}
		}
		// x/term counts runes as single columns. Keep wide prompts above the editable line.
		if visible && utf8.RuneCountInString(label) != len(label) {
			if _, err := fmt.Fprint(display, label, "\r\n"); err != nil {
				return "", err
			}
			label = "> "
		}
		editor.SetPrompt(label)
		line, err = editor.ReadLine()
		if ctx.Err() != nil || errors.Is(err, io.EOF) {
			_, _ = fmt.Fprint(stream.Writer, "\r\n")
			if ctx.Err() != nil {
				return "", lang.Localize(ctx.Err())
			}
			// The editor returns EOF for Ctrl+C and for Ctrl+D on an empty line.
			return "", lang.Localize(context.Canceled)
		}
		if errors.Is(err, term.ErrPasteIndicator) {
			return line, nil
		}
		return line, err
	}
}
