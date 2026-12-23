package provider

import "testing"

func TestImportID_MongoDBAtlasDatabaseUser(t *testing.T) {
	identity := "YXV0aF9kYXRhYmFzZV9uYW1l:JGV4dGVybmFs-cHJvamVjdF9pZA==:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3-dXNlcm5hbWU=:ODlhYmNkZWYwMTIzNDU2Nzg5YWJjZGVmL2dvb2dsZS1hcHBzfHVzZXJAZXhhbXBsZS5jb20="
	want := "0123456789abcdef01234567-89abcdef0123456789abcdef/google-apps|user@example.com-$external"

	tests := []struct {
		name      string
		storedID  string
		attrs     map[string]any
		want      string
		otherType string
	}{
		{
			name:     "from persisted attributes",
			storedID: identity,
			attrs: map[string]any{
				"project_id":         "0123456789abcdef01234567",
				"username":           "89abcdef0123456789abcdef/google-apps|user@example.com",
				"auth_database_name": "$external",
			},
			want: want,
		},
		{
			name:     "from framework identity when attributes missing",
			storedID: identity,
			want:     want,
		},
		{
			name:     "ignores unresolved template attributes",
			storedID: identity,
			attrs: map[string]any{
				"project_id":         "{{.Context.project.project_id}}",
				"username":           "89abcdef0123456789abcdef/google-apps|user@example.com",
				"auth_database_name": "$external",
			},
			want: want,
		},
		{
			name:     "passthrough when conversion is impossible",
			storedID: "already-an-import-id",
			want:     "already-an-import-id",
		},
		{
			name:      "other resource types unchanged",
			storedID:  identity,
			otherType: "github_team_membership",
			want:      identity,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resourceType := "mongodbatlas_database_user"
			if tt.otherType != "" {
				resourceType = tt.otherType
			}
			got := ImportID(resourceType, tt.storedID, tt.attrs)
			if got != tt.want {
				t.Errorf("ImportID() = %q, want %q", got, tt.want)
			}
		})
	}
}
