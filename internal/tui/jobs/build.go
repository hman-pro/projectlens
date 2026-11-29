package jobs

// BuildArgs returns a fresh argv that begins with the Spec's own Args and
// then appends the target's explicit flags: --db, --registry, --workspace and
// --repo, each only when set. The Spec is not mutated.
func BuildArgs(spec Spec, t RunnerTarget) []string {
	out := make([]string, 0, len(spec.Args)+8)
	out = append(out, spec.Args...)
	for _, f := range [][2]string{
		{"--db", t.DatabaseURL},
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
