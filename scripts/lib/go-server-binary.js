'use strict';

const path = require('node:path');
const { isWindows, targetKey } = require('../package/targets');

// Build and postinstall target the same native executable, even when building
// for another platform or from a temporary release worktree.
function resolveGoServerBinary(target) {
  const directory = path.join(path.resolve(target.repositoryRoot), 'bin', 'native', targetKey(target));
  return path.join(directory, isWindows(target) ? 'aih-server.exe' : 'aih-server');
}

module.exports = { resolveGoServerBinary };
