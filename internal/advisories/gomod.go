package main

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
)

var (
	requirement = regexp.MustCompile(`^\t([A-Za-z0-9._~/-]+) (v[A-Za-z0-9.+-]+)( // indirect)?$`)
	sumLine     = regexp.MustCompile(`^[A-Za-z0-9._~/-]+ v[A-Za-z0-9.+-]+(/go\.mod)? h1:[A-Za-z0-9+/]{43}=$`)
	// Go makes such a version of a commit that has no tag.
	pseudo = regexp.MustCompile(`^v?[0-9.]+-(?:[0-9a-z.]+\.)?[0-9]{14}-([0-9a-f]{12})$`)
	tag    = regexp.MustCompile(`^v?([0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9})$`)
	commit = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// split takes a go.mod apart: the version of each module that it requires, and everything else.
func split(mod []byte) (versions map[string]string, rest string) {
	versions = map[string]string{}
	var other strings.Builder
	block := false
	for line := range strings.Lines(string(mod)) {
		text := strings.TrimSuffix(line, "\n")
		if m := requirement.FindStringSubmatch(text); block && m != nil {
			versions[m[1]] = m[2]
			continue
		}
		block = text == "require (" || block && text != ")"
		other.WriteString(line)
	}
	return versions, other.String()
}

// proper says whether an update changes versions and nothing else. Go also writes other things into a
// go.mod, such as a newer Go, and a stranger could want a "replace" in it.
func proper(before, mod, sum []byte) error {
	_, was := split(before)
	if _, is := split(mod); is != was {
		return errors.New("the update changes more in go.mod than versions")
	}
	if len(sum) == 0 || !bytes.HasSuffix(sum, []byte("\n")) {
		return errors.New("the update has no whole go.sum")
	}
	for line := range strings.Lines(string(sum)) {
		if !sumLine.MatchString(strings.TrimSuffix(line, "\n")) {
			return errors.New("the update has something in go.sum that isn't a sum")
		}
	}
	return nil
}

// ref is what GitHub calls a version: its commit, or its tag. It's empty if this is neither.
func ref(version string) string {
	if m := pseudo.FindStringSubmatch(version); m != nil {
		return m[1]
	}
	if m := tag.FindStringSubmatch(version); m != nil {
		return "v" + m[1]
	}
	if commit.MatchString(version) {
		return version
	}
	return ""
}
