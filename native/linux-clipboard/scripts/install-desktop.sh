#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
BIN_DIR="${XDG_BIN_HOME:-${HOME}/.local/bin}"
APPS_DIR="${XDG_DATA_HOME:-${HOME}/.local/share}/applications"

ICON_DIR="${XDG_DATA_HOME:-${HOME}/.local/share}/icons/hicolor/128x128/apps"
mkdir -p "${BIN_DIR}" "${APPS_DIR}" "${ICON_DIR}"
install -m 644 "${APP_ROOT}/src/lumen_linux/icons/hicolor/128x128/apps/io.meadeo.AIHome.Lumen.png" "${ICON_DIR}/io.meadeo.AIHome.Lumen.png"
chmod +x "${APP_ROOT}/aih-lumen"
ln -sf "${APP_ROOT}/aih-lumen" "${BIN_DIR}/aih-lumen"

python3 - "${APP_ROOT}/packaging/io.meadeo.AIHome.Lumen.desktop" "${APPS_DIR}/io.meadeo.AIHome.Lumen.desktop" "${BIN_DIR}/aih-lumen" <<'PYTHON'
from pathlib import Path
import sys
template, destination, executable = sys.argv[1:]
argument = executable.replace('%', '%%')
for character in ('\\', '"', '$', chr(96)):
    argument = argument.replace(character, '\\' + character)
# The desktop entry parser unescapes backslashes before splitting Exec arguments.
quoted = '"' + argument.replace('\\', '\\\\') + '"'
Path(destination).write_text(Path(template).read_text().replace('Exec=aih-lumen', 'Exec=' + quoted))
PYTHON

if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "${APPS_DIR}" >/dev/null 2>&1 || true
fi

echo "Installed aih-lumen -> ${BIN_DIR}/aih-lumen"
echo "Installed desktop entry -> ${APPS_DIR}/io.meadeo.AIHome.Lumen.desktop"
