package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// ReleaseNotes identifies public, immutable text stored separately from the catalog.
type ReleaseNotes struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

func ReleaseNotesURL(product, version, digest string) string {
	return "/docs/release-notes/" + product + "/" + version + "/" + digest + ".txt"
}

// Files holds the files submitted with a catalog entry. A nil slice means that
// file was not submitted.
type Files struct {
	Notes, GatewayCompatibility, GatewaySample []byte
}

// PrepareEntry binds the submitted files' bytes to the entry before AWS access.
// An entry that names a file without submitting it is refused, so its bytes are
// always verified.
func PrepareEntry(product string, raw []byte, files Files) ([]byte, error) {
	owner, err := LookupProduct(product)
	if err != nil {
		return nil, err
	}
	var entry Entry
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entry); err != nil {
		return nil, err
	}
	if err := RequireJSONEOF(decoder); err != nil {
		return nil, err
	}
	if notes := files.Notes; notes != nil {
		if !utf8.Valid(notes) || len(bytes.TrimSpace(notes)) == 0 || bytes.IndexByte(notes, 0) >= 0 {
			return nil, errors.New("release notes must be nonempty UTF-8 text without NUL bytes")
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(notes))
		entry.ReleaseNotes = &ReleaseNotes{URL: ReleaseNotesURL(product, entry.Version, digest), SHA256: digest}
	} else if entry.ReleaseNotes != nil {
		return nil, errors.New("submit the notes file to verify release_notes bytes")
	}
	for _, file := range []struct {
		name, field string
		raw         []byte
		validate    func(Product, []byte) error
		target      **GatewayFile
	}{
		{"gateway compatibility file", "gateway_compatibility", files.GatewayCompatibility, ValidateGatewayCompatibilityFile, &entry.GatewayCompatibility},
		{"gateway sample file", "gateway_sample", files.GatewaySample, ValidateGatewaySampleFile, &entry.GatewaySample},
	} {
		if file.raw == nil {
			if *file.target != nil {
				return nil, fmt.Errorf("submit the %s to verify %s bytes", file.name, file.field)
			}
			continue
		}
		if err := file.validate(owner, file.raw); err != nil {
			return nil, err
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(file.raw))
		*file.target = &GatewayFile{URL: GatewayFileURL(product, entry.Version, digest), SHA256: digest}
	}
	prepared, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return nil, err
	}
	if _, err := MergeCatalogEntry(product, nil, prepared); err != nil {
		return nil, err
	}
	return append(prepared, '\n'), nil
}
