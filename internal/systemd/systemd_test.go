package systemd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const programPath = "/home/user/.local/bin/mm"

// fakeSystemctl logs its arguments and the names of the existing unit
// files. It fails if the arguments hold the failing word.
const fakeSystemctl = `
log=$1 dir=$2 failing=$3
shift 3
units=
for unit in "$dir"/*; do [ -f "$unit" ] && units="$units ${unit##*/}"; done
echo "$*:$units" >>"$log"
case " $* " in *" $failing "*) echo "no such luck" >&2; exit 1;; esac
`

const bothUnits = ": " + serviceName + " " + timerName

type fixture struct {
	timer   *Timer
	unitDir string
	logPath string
}

func newFixture(t *testing.T, failing string) fixture {
	t.Helper()
	dir := t.TempDir()
	f := fixture{unitDir: filepath.Join(dir, "systemd", "user"), logPath: filepath.Join(dir, "log")}
	timer, err := New(Config{
		UnitDir: f.unitDir,
		Command: []string{"sh", "-c", fakeSystemctl, "systemctl", f.logPath, f.unitDir, failing},
	})
	require.NoError(t, err)
	f.timer = timer
	return f
}

// calls returns the calls of systemctl and forgets them.
func (f fixture) calls(t *testing.T) []string {
	t.Helper()
	content, err := os.ReadFile(f.logPath)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	require.NoError(t, os.Remove(f.logPath))
	return strings.Split(strings.TrimSpace(string(content)), "\n")
}

func (f fixture) service(t *testing.T) []string {
	t.Helper()
	content, err := os.ReadFile(f.timer.unitPath(serviceName))
	require.NoError(t, err)
	return strings.Split(string(content), "\n")
}

func TestInstallWritesTheUnitsBeforeItStartsTheTimer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "none")
	require.NoError(t, f.timer.Install(context.Background(), programPath, nil))
	require.Equal(t, []string{
		"--user link " + f.timer.unitPath(serviceName) + " " + f.timer.unitPath(timerName) + bothUnits,
		"--user daemon-reload" + bothUnits,
		"--user enable --now " + timerName + bothUnits,
	}, f.calls(t))
	service := f.service(t)
	require.Contains(t, service, "Type=oneshot")
	require.Contains(t, service, "TimeoutStartSec=10min", "a oneshot service has no timeout by default")
	require.Contains(t, service, `ExecStart="`+programPath+`" watcher run`)
	timer, err := os.ReadFile(f.timer.unitPath(timerName))
	require.NoError(t, err)
	require.Contains(t, string(timer), "\nOnCalendar=*:0/5\n")
	require.Contains(t, string(timer), "\nWantedBy=timers.target\n")
}

func TestASecondInstallReplacesTheUnits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "none")
	require.NoError(t, f.timer.Install(context.Background(), programPath, map[string]string{"TMUX_TMPDIR": "/run/user/tmux"}))
	require.NoError(t, f.timer.Install(context.Background(), "/opt/mm", nil))
	service := f.service(t)
	require.Contains(t, service, `ExecStart="/opt/mm" watcher run`)
	require.NotContains(t, strings.Join(service, "\n"), "Environment=")
}

func TestTheServiceCarriesAVariableOnlyWhenItIsSet(t *testing.T) {
	t.Parallel()
	names := []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "TMUX_TMPDIR"}
	for _, setName := range names {
		environment := map[string]string{}
		for _, name := range names {
			environment[name] = ""
		}
		environment[setName] = "/home/user/dir"
		unit, err := serviceUnit(programPath, environment)
		require.NoError(t, err)
		require.Equal(t, 1, strings.Count(unit, "Environment="), setName)
		require.Contains(t, unit, "\nEnvironment=\""+setName+"=/home/user/dir\"\n")
	}
}

func TestTheServiceEscapesSpecialCharacters(t *testing.T) {
	t.Parallel()
	unit, err := serviceUnit(`/opt/my "%h" $x\mm`, map[string]string{"XDG_DATA_HOME": `/home/user/a b%u"c\d$HOME`})
	require.NoError(t, err)
	require.Contains(t, unit, "\n"+`ExecStart="/opt/my \"%%h\" $x\\mm" watcher run`+"\n")
	require.Contains(t, unit, "\n"+`Environment="XDG_DATA_HOME=/home/user/a b%%u\"c\\d$HOME"`+"\n")
}

func TestInstallRejectsAValueThatAUnitCannotHold(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		programPath, value string
		want               error
	}{
		{"mm", "", errRelativePath},
		{"", "", errRelativePath},
		{"/opt/a\nb", "", errBadValue},
		{programPath, "/a\nExecStart=/b", errBadValue},
		{programPath, "/a\xff", errBadValue},
	} {
		f := newFixture(t, "none")
		err := f.timer.Install(context.Background(), test.programPath, map[string]string{"XDG_DATA_HOME": test.value})
		require.ErrorIs(t, err, test.want)
		require.Empty(t, f.calls(t))
		require.NoDirExists(t, f.unitDir)
	}
}

func TestUninstallStopsTheUnitsBeforeItRemovesThem(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "none")
	require.NoError(t, f.timer.Install(context.Background(), programPath, nil))
	f.calls(t)
	require.NoError(t, f.timer.Uninstall(context.Background()))
	require.Equal(t, []string{
		"--user stop " + timerName + bothUnits,
		"--user stop " + serviceName + bothUnits,
		"--user disable " + timerName + " " + serviceName + bothUnits,
		"--user daemon-reload:",
	}, f.calls(t))
}

func TestUninstallWithoutUnitsDoesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "none")
	require.NoError(t, f.timer.Uninstall(context.Background()))
	require.Empty(t, f.calls(t))
}

func TestUninstallFinishesAnInterruptedOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "none")
	require.NoError(t, f.timer.Install(context.Background(), programPath, nil))
	f.calls(t)
	require.NoError(t, os.Remove(f.timer.unitPath(serviceName)))
	require.NoError(t, f.timer.Uninstall(context.Background()))
	require.NoFileExists(t, f.timer.unitPath(timerName))
	require.NotContains(t, strings.Join(f.calls(t), "\n"), serviceName)
}

func TestAFailureOfSystemctlIsReported(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "enable")
	err := f.timer.Install(context.Background(), programPath, nil)
	require.ErrorContains(t, err, "enable --now "+timerName)
	require.ErrorContains(t, err, "no such luck")

	f = newFixture(t, "disable")
	require.NoError(t, f.timer.Install(context.Background(), programPath, nil))
	require.Error(t, f.timer.Uninstall(context.Background()))
	require.FileExists(t, f.timer.unitPath(timerName))
	require.FileExists(t, f.timer.unitPath(serviceName))
}

func TestNewRequiresEverySetting(t *testing.T) {
	t.Parallel()
	_, err := New(Config{Command: []string{"systemctl"}})
	require.ErrorIs(t, err, errMissingInput)
	_, err = New(Config{UnitDir: "/home/user/.config/systemd/user"})
	require.ErrorIs(t, err, errMissingInput)
}
