package provider

import (
	"encoding/base64"
	"regexp"
	"strings"
)

// Terraform Plugin Framework encodes resource identity as
// `{b64(attr)}:{b64(value)}-{b64(attr)}:{b64(value)}-...`.
// Atlas ImportResourceState expects a different string for database users.
var frameworkIdentityPair = regexp.MustCompile(`(?:^|-)([A-Za-z0-9+/=]+):([A-Za-z0-9+/=]+)`)

// ImportID returns the ID a provider's ImportResourceState accepts.
// storedID is the value persisted at create time (often a Framework identity).
func ImportID(resourceType, storedID string, attrs map[string]any) string {
	switch resourceType {
	case "mongodbatlas_database_user":
		if id := databaseUserImportID(storedID, attrs); id != "" {
			return id
		}
	}
	return storedID
}

func databaseUserImportID(storedID string, attrs map[string]any) string {
	projectID := attrString(attrs, "project_id")
	username := attrString(attrs, "username")
	authDB := attrString(attrs, "auth_database_name")

	if !usableImportPart(projectID) || !usableImportPart(username) || !usableImportPart(authDB) {
		decoded := decodeFrameworkIdentity(storedID)
		if projectID == "" || !usableImportPart(projectID) {
			projectID = decoded["project_id"]
		}
		if username == "" || !usableImportPart(username) {
			username = decoded["username"]
		}
		if authDB == "" || !usableImportPart(authDB) {
			authDB = decoded["auth_database_name"]
		}
	}

	if !usableImportPart(projectID) || !usableImportPart(username) || !usableImportPart(authDB) {
		return storedID
	}
	// Hyphen form is required when username contains '/'.
	return projectID + "-" + username + "-" + authDB
}

func attrString(attrs map[string]any, key string) string {
	if attrs == nil {
		return ""
	}
	v, ok := attrs[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func usableImportPart(s string) bool {
	return s != "" && !strings.Contains(s, "{{") && !strings.Contains(s, "<no value>")
}

func decodeFrameworkIdentity(id string) map[string]string {
	if !strings.Contains(id, ":") {
		return nil
	}
	out := make(map[string]string)
	for _, m := range frameworkIdentityPair.FindAllStringSubmatch(id, -1) {
		key, err := decodeIdentityB64(m[1])
		if err != nil {
			return nil
		}
		val, err := decodeIdentityB64(m[2])
		if err != nil {
			return nil
		}
		out[key] = val
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func decodeIdentityB64(s string) (string, error) {
	padded := s
	if rem := len(s) % 4; rem != 0 {
		padded += strings.Repeat("=", 4-rem)
	}
	b, err := base64.StdEncoding.DecodeString(padded)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
