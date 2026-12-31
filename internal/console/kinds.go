//go:build linux || darwin

// Package console sends the files that Operator writes to the INTRUSIVE.AI Console and
// fetches them again. The console decides what it accepts; this package only has to
// recognise the files and carry them exactly as they are.
package console

import "slices"

// Kind is one kind of file that the console stores.
type Kind struct {
	ID string
	// File is the name of its main file. A capability manifest's holds its digest.
	File string
	// Folder is set when the whole folder is the file, and not one document in it.
	Folder bool
	// Named is set when it belongs to the organization under a name of its own, and
	// not to a collection.
	Named bool
	// Test is set when there is one for each test.
	Test bool
	// formats are what its document says it is, without the version. The console says
	// which versions it accepts.
	formats []string
}

const (
	Blueprint    = "environment-blueprint"
	Manifest     = "capability-manifest"
	Profile      = "target-profile"
	Requirements = "pqc-requirements"
	Template     = "scenario-template"
	bundle       = "scenario-bundle"
	pqcBundle    = "pqc-bundle"

	blueprintFile    = "environment.yaml"
	capabilitiesFile = "capabilities.json"
	exportFile       = "export.json"
	receiptFile      = "receipt.json"
	// Interceptor writes this into a blueprint's folder when it seals it, and again
	// wherever the blueprint is used. It is no part of the blueprint.
	lockFile = "environment.lock.json"
)

// Kinds is every kind, in the order a test makes them.
var Kinds = []Kind{
	{ID: "architecture", File: "architecture.json", formats: []string{"operator.dev/review-architecture"}},
	{ID: "threat-model", File: "threat-model.json", formats: []string{"operator.dev/review-threat-model"}},
	{ID: "vulnerability", File: "vulnerability.json", formats: []string{"operator.dev/review-vulnerability"}},
	{ID: "cryptography", File: "cryptography.json", formats: []string{"operator.dev/review-cryptography"}},
	{ID: Template, File: "scenario-template.json", Named: true, formats: []string{"operator.dev/scenario-template"}},
	{ID: Profile, File: "target-profile.json", Named: true, formats: []string{"operator.dev/target-profile"}},
	{ID: Requirements, File: "pqc-requirements.json", Named: true, formats: []string{"operator.dev/pqc-requirements"}},
	{ID: Blueprint, File: blueprintFile, Folder: true},
	{ID: Manifest, formats: []string{"interceptor.dev/capability-manifest", "operator.dev/http-capabilities"}},
	{ID: bundle, File: "scenario-bundle.json", formats: []string{"operator.dev/scenario-bundle"}},
	{ID: pqcBundle, File: "scenario-bundle.json"}, // the same format, with a pqc part
	{ID: "test-report", File: "report.json", Test: true, formats: []string{"operator.dev/campaign-report"}},
	{ID: "test-export", File: exportFile, Folder: true, Test: true, formats: []string{"operator.dev/campaign-export"}},
}

// KindOf finds a kind by its ID.
func KindOf(id string) (Kind, bool) {
	return kindWhere(func(k Kind) bool { return k.ID == id })
}

func kindWhere(match func(Kind) bool) (Kind, bool) {
	i := slices.IndexFunc(Kinds, match)
	if i < 0 {
		return Kind{}, false
	}
	return Kinds[i], true
}
