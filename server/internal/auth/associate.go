package auth

import "strings"

// AssociateEmailDomain is reserved for accounts created without sign-in.
const AssociateEmailDomain = "associate.multica.invalid"

// A member's editable kind alone never authorizes delegated access.
func IsAssociateEmail(email string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(email)), "@"+AssociateEmailDomain)
}
