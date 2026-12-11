// Package skill writes the agent skill that ships inside the program.
package skill

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"xiaolingtong/internal/ops"
)

//go:embed SKILL.md
var skillMD string

//go:embed api.md
var apiMD string

// Name of the skill and its folder.
const Name = "xiaolingtong"

// Files renders the skill for the program at exe.
func Files(exe string) map[string]string {
	var core strings.Builder
	core.WriteString("| 命令 | 作用 |\n| --- | --- |\n")
	for _, o := range ops.Sorted() {
		if o.Core {
			use := strings.TrimPrefix(o.Usage(), "xlt ")
			if i := strings.Index(use, " [--"); i > 0 {
				use = use[:i]
			}
			fmt.Fprintf(&core, "| `%s` | %s |\n", use, o.Summary)
		}
	}
	slash := filepath.ToSlash(exe)
	r := strings.NewReplacer("{{XLT}}", slash, "{{XLT_BASH}}", slash, "{{XLT_JSON}}", slash, "{{CORE}}", strings.TrimSpace(core.String()))
	return map[string]string{"SKILL.md": r.Replace(skillMD), "references/commands.md": ops.Manual(), "references/api.md": r.Replace(apiMD)}
}

// Targets returns the known agents' skill folders. Only agents that exist on this computer are included unless all is set.
func Targets(home string, all bool) map[string]string {
	out := map[string]string{}
	for name, dir := range map[string]string{"claude": ".claude", "codex": ".codex", "agents": ".agents"} {
		if _, err := os.Stat(filepath.Join(home, dir)); err == nil || all {
			out[name] = filepath.Join(home, dir, "skills")
		}
	}
	return out
}

// Install writes the skill into a skills folder and returns the skill's own folder.
func Install(skillsDir, exe string) (string, error) {
	dir := filepath.Join(skillsDir, Name)
	for name, body := range Files(exe) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}
