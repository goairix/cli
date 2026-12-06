// Package locale selects human-readable text for one CLI invocation.
package locale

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
