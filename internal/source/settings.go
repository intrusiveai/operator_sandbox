//go:build linux || darwin

package source

import "bytes"

// SettingsMask masks secrets in text that does not come from a source file, with
// the same rules.
type SettingsMask struct {
	masker masker
	places []Masked
}

func NewSettingsMask() *SettingsMask {
	return &SettingsMask{masker: masker{numbers: map[string]int{}, known: map[string]string{}}, places: []Masked{}}
}

// Text masks one text, such as NAME=value. The place is recorded with each mask.
func (s *SettingsMask) Text(place, text string) string {
	list := secrets("settings.env", text)
	s.masker.learn(text, list)
	out, found := s.masker.apply(text, list)
	for _, m := range found {
		m.Path = place
		s.places = append(s.places, m)
	}
	return out
}

// Masked says where secrets were and what kind they are, never their values.
func (s *SettingsMask) Masked() []Masked { return s.places }

// Contains reports whether the copy holds this exact text.
func (c *Copy) Contains(text string) bool { return bytes.Contains(c.content, []byte(text)) }
