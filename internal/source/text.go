//go:build linux || darwin

package source

import "bytes"

// Mask masks secrets in text that does not come from a source file, with the same
// rules.
type Mask struct {
	masker masker
	places []Masked
}

func NewMask() *Mask {
	return &Mask{masker: masker{numbers: map[string]int{}, known: map[string]string{}}, places: []Masked{}}
}

// Setting masks one setting, such as NAME=value, or a word of a command. The place is
// recorded with each mask.
func (s *Mask) Setting(place, text string) string { return s.text("settings.env", place, text) }

// Prose masks text written for people, where "password: ..." need not be a value.
func (s *Mask) Prose(place, text string) string { return s.text("text.md", place, text) }

func (s *Mask) text(kind, place, text string) string {
	list := secrets(kind, text)
	s.masker.learn(text, list)
	out, found := s.masker.apply(text, list)
	for _, m := range found {
		m.Path = place
		s.places = append(s.places, m)
	}
	return out
}

// Masked says where secrets were and what kind they are, never their values.
func (s *Mask) Masked() []Masked { return s.places }

// Contains reports whether the copy holds this exact text.
func (c *Copy) Contains(text string) bool { return bytes.Contains(c.content, []byte(text)) }
