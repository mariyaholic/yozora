#!/usr/bin/env bash
set -euo pipefail
repo=${1:-$(cd "$(dirname "$0")/.." && pwd)}
# Logic-only test copy: Windows integrations below are stubbed, not exercised.
d=$(mktemp -d /tmp/yozora-linux-shadow.XXXXXX)
trap 'rm -rf "$d"' EXIT
mkdir -p "$d/internal"
cp "$repo/go.mod" "$repo/go.sum" "$d/"
cp -r "$repo/assets" "$d/assets"
for p in art browserwin config devagents discordipc localplayer player presence server smtc template spotifyapi update version; do cp -r "$repo/internal/$p" "$d/internal/"; done
rm -f "$d/internal/update/sig_windows.go" "$d/internal/update/sig_windows_test.go"
rm -f "$d/internal/localplayer/localplayer_windows.go"
cat > "$d/internal/localplayer/stub.go" <<'GO'
package localplayer
import "uika-resonance/internal/player"
func Enumerate([]player.Track) []player.Track { return nil }
GO
rm -f "$d/internal/devagents/procs_windows.go"
if [ ! -f "$d/internal/devagents/procs_other.go" ]; then
  cat > "$d/internal/devagents/procs_other.go" <<'GO'
//go:build yozoradev
package devagents
func listRunningProcesses() []string { return nil }
GO
fi
sed -i 's~//go:build !windows && yozoradev~//go:build yozoradev~' "$d/internal/devagents/procs_other.go"
find "$d/internal" -name '*.go' -exec sed -i -E '1,3{s~^//go:build windows$~~;s~^//go:build windows && !yozoradev$~//go:build !yozoradev~;s~^//go:build windows && yozoradev$~//go:build yozoradev~;}' {} +
python3 - "$d/internal/server/diagnostics.go" <<'PY'
import sys
p = sys.argv[1]
s = open(p).read().replace('\n\t"syscall"', '').replace('\n\t"unsafe"', '')
a = s.index('// windowsBuild reads')
s = s[:a] + 'var osBuild = func() string { return "" }\n'
open(p, 'w').write(s)
PY
rm -f "$d/internal/browserwin/windows.go" "$d/internal/browserwin/uia_"*.go "$d/internal/browserwin/"*_test.go
cat > "$d/internal/browserwin/os_linux.go" <<'GO'
package browserwin
import "errors"
type Window struct { HWND uintptr; Title string }
func Enumerate() []Window { return nil }
func ReadAddressBar(uintptr) (string,error) { return "",errors.New("stub") }
func ReadTabNames(uintptr,int) ([]string,error) { return nil,errors.New("stub") }
GO
rm -rf "$d/internal/smtc"; mkdir "$d/internal/smtc"
cp "$repo/internal/smtc/players.go" "$repo/internal/smtc/players_test.go" "$d/internal/smtc/"
sed -i -E '1,3{s~^//go:build windows$~~;}' "$d/internal/smtc/players.go" "$d/internal/smtc/players_test.go"
cat > "$d/internal/smtc/stub.go" <<'GO'
package smtc
import "time"
type Track struct { AppID,Title,Subtitle,Artist,AlbumTitle,AlbumArtist string; TrackNumber int32; Playing bool; PositionSec,DurationSec float64; LastUpdated time.Time; Thumb func()([]byte,error) }
GO
mkdir "$d/internal/credman"
cat > "$d/internal/credman/stub.go" <<'GO'
package credman
import "errors"
func Get(string)(string,error){return "",errors.New("stub")}
func Set(string,string)error{return nil}
func Delete(string)error{return nil}
GO
mkdir "$d/internal/sysutil"
cat > "$d/internal/sysutil/stub.go" <<'GO'
package sysutil
func InstallAutostart() error { return nil }
func RemoveAutostart() error { return nil }
func AutostartEnabled() bool { return false }
GO
rm "$d/internal/discordipc/"*_test.go
python3 - "$d/internal/discordipc/ipc.go" <<'PY'
import sys
p=sys.argv[1]
s=open(p).read().replace('\n\t"github.com/Microsoft/go-winio"\n','\n')
a=s.index('func dialPipe('); b=s.index('\nfunc Dial()',a)
s=s[:a]+'func dialPipe(path string) (Transport, error) { return nil, errors.New("Linux test stub") }\n'+s[b:]
open(p,'w').write(s)
PY
cd "$d"
go test ./internal/presence ./internal/spotifyapi ./internal/player ./internal/localplayer ./internal/config ./internal/art ./internal/template ./internal/smtc ./internal/server ./internal/update -count=10 -timeout=3m
go test -tags yozoradev ./internal/devagents ./internal/presence ./internal/server -count=10 -timeout=3m
go test -race ./internal/presence ./internal/spotifyapi -count=100 -timeout=3m
go test -race -tags yozoradev ./internal/devagents ./internal/presence ./internal/server -count=10 -timeout=3m
go test -race ./internal/config ./internal/server ./internal/update -count=10 -timeout=3m
