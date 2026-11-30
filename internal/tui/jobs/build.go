package jobs

import "strings"

// databaseURLEnv is the variable lens reads when no --db is given.
const databaseURLEnv = "PROJECTLENS_DATABASE_URL"

// BuildArgs returns a fresh argv that begins with the Spec's own Args and
// then appends the target's explicit flags: --registry, --workspace and
// --repo, each only when set. The database URL is not among them: it may
// carry a password, and argv shows in ps, the job header and the logs, so it
// travels in the child's environment (ChildEnv). The Spec is not mutated.
func BuildArgs(spec Spec, t RunnerTarget) []string {
	out := make([]string, 0, len(spec.Args)+6)
	out = append(out, spec.Args...)
	for _, f := range [][2]string{
		{"--registry", t.RegistryPath},
		{"--workspace", t.Workspace},
		{"--repo", t.Repo},
	} {
		if f[1] != "" {
			out = append(out, f[0], f[1])
		}
	}
	return out
}

// ChildEnv returns a fresh copy of base for the child process with
// PROJECTLENS_DATABASE_URL set to the target's URL, replacing any inherited
// value. An empty URL leaves base as is. base is not mutated.
func ChildEnv(base []string, t RunnerTarget) []string {
	if t.DatabaseURL == "" {
		return append([]string(nil), base...)
	}
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if !strings.HasPrefix(kv, databaseURLEnv+"=") {
			out = append(out, kv)
		}
	}
	return append(out, databaseURLEnv+"="+t.DatabaseURL)
}
