package httpeval

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Case is one labelled caller. Expect is an endpoint id or "none".
type Case struct {
	Caller string   `yaml:"caller"`
	Expect string   `yaml:"expect"`
	Tags   []string `yaml:"tags,omitempty"`
}

// CaseFile is a labelled-case file. Seed is set when the file was sampled.
type CaseFile struct {
	Workspace string `yaml:"workspace,omitempty"`
	Seed      *int64 `yaml:"seed,omitempty"`
	Cases     []Case `yaml:"cases"`
}

// LoadCases reads a labelled-case file and rejects any case with no expect.
func LoadCases(path string) (CaseFile, error) {
	var cf CaseFile
	b, err := os.ReadFile(path)
	if err != nil {
		return cf, fmt.Errorf("read cases %s: %w", path, err)
	}
	if err := yaml.Unmarshal(b, &cf); err != nil {
		return CaseFile{}, fmt.Errorf("parse cases %s: %w", path, err)
	}
	for _, c := range cf.Cases {
		if c.Expect == "" {
			return CaseFile{}, fmt.Errorf("cases %s: case for caller %q has an empty expect (use an endpoint id or none)", path, c.Caller)
		}
	}
	return cf, nil
}
