package brand

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const DefaultEngineVersion = "0.2.4-dev"

type SemVer struct {
	Major, Minor, Patch int
	Prerelease          string
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(dev|nightly\.[0-9]{8}(?:\.[1-9][0-9]*)?))?$`)

func ParseVersion(s string) (SemVer, error) {
	m := versionPattern.FindStringSubmatch(s)
	if m == nil {
		return SemVer{}, fmt.Errorf("invalid engine version")
	}
	a, e1 := strconv.Atoi(m[1])
	b, e2 := strconv.Atoi(m[2])
	c, e3 := strconv.Atoi(m[3])
	if e1 != nil || e2 != nil || e3 != nil {
		return SemVer{}, fmt.Errorf("version component overflow")
	}
	return SemVer{a, b, c, m[4]}, nil
}

func ValidateStep(prev, next string) error { return ValidateStepWithPolicy(prev, next, false) }

func ValidateStepWithPolicy(prev, next string, allowMinorBump bool) error {
	p, err := ParseVersion(prev)
	if err != nil {
		return err
	}
	n, err := ParseVersion(next)
	if err != nil {
		return err
	}
	if n.Major != p.Major || n.Minor < p.Minor || n.Minor > p.Minor+1 {
		return fmt.Errorf("major or minor jump denied")
	}
	if n.Minor == p.Minor+1 {
		if !allowMinorBump || n.Patch != 0 {
			return fmt.Errorf("minor bump requires explicit policy")
		}
		return nil
	}
	if n.Patch < p.Patch || n.Patch > p.Patch+1 {
		return fmt.Errorf("patch jump denied")
	}
	if n.Patch == p.Patch && !prereleaseForward(p.Prerelease, n.Prerelease) {
		return fmt.Errorf("prerelease rollback denied")
	}
	return nil
}

func prereleaseForward(prev, next string) bool {
	if prev == next {
		return true
	}
	if next == "" {
		return true
	}
	if prev == "" {
		return false
	}
	if prev == "dev" {
		return strings.HasPrefix(next, "nightly.")
	}
	if !strings.HasPrefix(prev, "nightly.") || !strings.HasPrefix(next, "nightly.") {
		return false
	}
	p, n := strings.Split(prev, "."), strings.Split(next, ".")
	if p[1] != n[1] {
		return n[1] > p[1] // Fixed-width YYYYMMDD.
	}
	if len(p) != len(n) {
		return len(n) > len(p)
	}
	if len(p) == 2 {
		return false
	}
	return len(n[2]) > len(p[2]) || (len(n[2]) == len(p[2]) && n[2] > p[2])
}
