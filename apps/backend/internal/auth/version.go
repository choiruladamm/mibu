package auth

import (
	"errors"
	"strconv"
	"strings"
)

// SemVer represents a parsed semver-ish version (major.minor[.patch][-prerelease][+build]).
type SemVer struct {
	Major int
	Minor int
	Patch int
	isPre bool
}

// ParseVersion parses a semver-ish string such as "1.2.3", "v1.2.3", or "1.2.3+42".
func ParseVersion(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SemVer{}, errors.New("auth: empty version")
	}

	s = strings.TrimPrefix(s, "v")

	if base, _, hasBuild := strings.Cut(s, "+"); hasBuild {
		s = base
	}

	var isPre bool

	if base, pre, hasPre := strings.Cut(s, "-"); hasPre {
		if pre == "" {
			return SemVer{}, errors.New("auth: empty prerelease version")
		}

		s = base
		isPre = true
	}

	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return SemVer{}, errors.New("auth: invalid version format")
	}

	nums := make([]int, 3)

	for i, part := range parts {
		if part == "" {
			return SemVer{}, errors.New("auth: empty version component")
		}

		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return SemVer{}, errors.New("auth: invalid version number")
		}

		nums[i] = n
	}

	return SemVer{
		Major: nums[0],
		Minor: nums[1],
		Patch: nums[2],
		isPre: isPre,
	}, nil
}

// LessThan reports whether v is older than other.
func (v SemVer) LessThan(other SemVer) bool {
	if v.Major != other.Major {
		return v.Major < other.Major
	}

	if v.Minor != other.Minor {
		return v.Minor < other.Minor
	}

	if v.Patch != other.Patch {
		return v.Patch < other.Patch
	}

	return v.isPre && !other.isPre
}
