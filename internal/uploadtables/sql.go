// Package uploadtables validates SQL identifiers at the configuration boundary.
package uploadtables

import (
	"fmt"
	"regexp"
)

var portableIdentifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Validate accepts a single portable, lower-case SQL identifier, not SQL,
// qualified paths or quoted fragments. Identifiers must still be quoted by
// the relevant repository or dialect.
func Validate(name string) error {
	if !portableIdentifier.MatchString(name) {
		return fmt.Errorf(
			"invalid GoUploads SQL identifier %q: use 1–63 lower-case ASCII letters, digits or underscores, "+
				"starting with a letter or underscore", name,
		)
	}
	return nil
}
