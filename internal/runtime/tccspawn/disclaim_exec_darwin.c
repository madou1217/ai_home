//go:build ignore

// In-place TCC responsibility disclaim launcher for third-party macOS apps
// spawned by AIH (for example Chrome/Edge inside accountbrowserhost).
//
// With POSIX_SPAWN_SETEXEC, posix_spawn replaces THIS process image with the
// target executable (same PID, same parent PID, same process group), so callers
// supervising PID/PPID/PGID keep working unchanged. Setting
// responsibility_spawnattrs_setdisclaim(1) detaches TCC responsibility from AIH's
// service wrapper, so a browser's own microphone/camera/other prompts are
// attributed to the browser bundle instead of AI Home.
#include <spawn.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

extern char **environ;
extern int responsibility_spawnattrs_setdisclaim(posix_spawnattr_t *attrs, int disclaim);

int main(int argc, char **argv) {
  if (argc < 2) {
    fprintf(stderr, "usage: aih-disclaim-exec <exe> [args...]\n");
    return 64;
  }
  posix_spawnattr_t attr;
  posix_spawnattr_init(&attr);
  short flags = 0;
  posix_spawnattr_getflags(&attr, &flags);
  posix_spawnattr_setflags(&attr, flags | POSIX_SPAWN_SETEXEC);
  responsibility_spawnattrs_setdisclaim(&attr, 1);
  int rc = posix_spawn(NULL, argv[1], NULL, &attr, &argv[1], environ);
  posix_spawnattr_destroy(&attr);
  if (rc != 0) {
    fprintf(stderr, "aih-disclaim-exec: %s: %s\n", argv[1], strerror(rc));
    return 127;
  }
  return 127;
}