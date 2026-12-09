package apps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func prepareCodexCaskAction(ctx context.Context, action string, plan *LifecyclePlan, opts Options) error {
	// Homebrew can autoremove orphaned formulae unrelated to this cask.
	plan.Env = mergePlanEnv(plan.Env, map[string]string{
		"HOMEBREW_NO_AUTOREMOVE":      "1",
		"HOMEBREW_NO_INSTALL_CLEANUP": "1",
	})
	query := *plan
	query.Args = []string{"--prefix"}
	result := runSourceManager(ctx, query, opts, planExecOptions(10*time.Second, opts.Env, query.Env))
	prefix := strings.TrimSpace(result.Stdout)
	if !result.OK || !filepath.IsAbs(prefix) || strings.ContainsAny(prefix, "\r\n\x00") {
		return errors.New("无法确认所选 Homebrew 的安装目录")
	}
	link := filepath.Join(prefix, "bin", "codex")
	if _, err := os.Lstat(link); err == nil {
		if action != "uninstall" && !insideAppRoot(filepath.Join(prefix, "Caskroom", "codex"), link) {
			plan.Args = append(plan.Args, "--no-binaries")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// The public entry may change after discovery, including during download.
	if action == "update" || action == "uninstall" {
		protectCodexCaskUnlink(plan)
	}
	return nil
}

// Homebrew's --no-binaries applies to installation. During an upgrade or
// uninstall, the stored cask's binary artifact can unlink an unrelated symlink
// at prefix/bin/codex. Keep Homebrew's native command, receipts, dependency
// handling and locking. Guard that one artifact operation inside this process,
// without moving the live entry or writing to the Homebrew installation.
func protectCodexCaskUnlink(plan *LifecyclePlan) {
	plan.Args = append([]string{"ruby", "-e", codexCaskOwnershipGuard, "--"}, plan.Args...)
	plan.Env = mergePlanEnv(plan.Env, map[string]string{"HOMEBREW_DEVELOPER": "1"})
}

const codexCaskOwnershipGuard = `
action = ARGV.shift
abort "Unsupported Codex cask operation" unless %w[upgrade uninstall].include?(action)
require "cmd/#{action}"
require "cask/artifact/binary"

artifact = Cask::Artifact::Binary
required = %i[cask source target uninstall_phase]
abort "Homebrew cannot verify cask symlink ownership" unless required.all? { |m| artifact.public_method_defined?(m) }
artifact.prepend(Module.new do
  def uninstall_phase(**options)
    if cask.token == "codex" && target == HOMEBREW_PREFIX/"bin/codex" &&
       target.symlink? && !File.identical?(source, target)
      puts "Preserving #{target} (owned by a different installation)"
      return
    end
    super
  end
end)
command = Homebrew::AbstractCommand.command(action).new(ARGV)
Homebrew.running_command = action
Context.current = command.args.context
command.run
exit 1 if Homebrew.failed?
`
