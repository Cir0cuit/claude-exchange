package install

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Scheduler names.
const (
	unitSync  = "claude-exchange-sync.service"
	unitTimer = "claude-exchange-sync.timer"
	unitFinal = "claude-exchange-final.service"
	taskName  = "ClaudeExchangeSync"
)

// systemdUnitDir is ~/.config/systemd/user (XDG_CONFIG_HOME honoured unless
// the environment is isolated with CX_HOME).
func systemdUnitDir(env *core.Env) string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" && !env.Isolated {
		return filepath.Join(x, "systemd", "user")
	}
	return filepath.Join(env.Home, ".config", "systemd", "user")
}

// systemdQuote quotes an ExecStart path when it needs it.
func systemdQuote(path string) string {
	if strings.ContainsAny(path, " \t\"'\\;$%") {
		r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
		return `"` + r.Replace(path) + `"`
	}
	return path
}

// systemdUnits returns the three unit files (name → content) of DESIGN §10.
func systemdUnits(localBin string) map[string]string {
	cmd := systemdQuote(localBin) + " sync --quiet"
	// At logout a sync started by the SessionEnd hook may still hold the
	// lock; the final sync waits for it instead of giving up at once.
	final := cmd + " --wait"
	return map[string]string{
		unitSync: `[Unit]
Description=claude-exchange: mirror Claude Code data to the exchange

[Service]
Type=oneshot
ExecStart=` + cmd + `
Nice=10
IOSchedulingClass=idle
`,
		unitTimer: `[Unit]
Description=claude-exchange: sync every 15 minutes

[Timer]
OnStartupSec=2min
OnUnitActiveSec=15min
AccuracySec=1min

[Install]
WantedBy=timers.target
`,
		unitFinal: `[Unit]
Description=claude-exchange: last sync at logout and shutdown

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/true
ExecStop=` + final + `
TimeoutStopSec=60

[Install]
WantedBy=default.target
`,
	}
}

// unitOrder is the order units are written and reported in.
var unitOrder = []string{unitSync, unitTimer, unitFinal}

// schtasksCreateArgs is the argument vector that creates the Windows
// scheduled task from the XML definition written by taskXML.
func schtasksCreateArgs(xmlPath string) []string {
	return []string{"/Create", "/F", "/TN", taskName, "/XML", xmlPath}
}

// taskXML is the scheduled task definition: every 15 minutes, also on
// battery (schtasks /SC MINUTE cannot turn off "start only on AC power"),
// never two at once, at most 10 minutes per run, or 6 hours when it also
// sends to a server: a large batch must be able to finish over a slow line. It is UTF-16 with a byte
// order mark, the encoding schtasks /XML expects.
func taskXML(cxw string, now time.Time, server bool) []byte {
	limit := "PT10M"
	if server {
		limit = "PT6H"
	}
	var esc bytes.Buffer
	_ = xml.EscapeText(&esc, []byte(cxw))
	doc := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>claude-exchange: mirror Claude Code data to the exchange</Description>
  </RegistrationInfo>
  <Triggers>
    <TimeTrigger>
      <Repetition>
        <Interval>PT15M</Interval>
        <StopAtDurationEnd>false</StopAtDurationEnd>
      </Repetition>
      <StartBoundary>` + now.Local().Format("2006-01-02T15:04:05") + `</StartBoundary>
      <Enabled>true</Enabled>
    </TimeTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>` + limit + `</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + esc.String() + `</Command>
      <Arguments>sync --quiet</Arguments>
    </Exec>
  </Actions>
</Task>
`
	units := utf16.Encode([]rune(strings.ReplaceAll(doc, "\n", "\r\n")))
	out := make([]byte, 0, 2+2*len(units))
	out = append(out, 0xFF, 0xFE)
	for _, u := range units {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

// taskRunsOnBattery checks the XML printed by schtasks /Query /XML (UTF-16
// or not) for the settings taskXML writes and for the program it runs.
func taskRunsOnBattery(queryOut, cxw string) (onBattery, rightProgram bool) {
	text := strings.ReplaceAll(queryOut, "\x00", "")
	onBattery = strings.Contains(text, "<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>")
	var esc bytes.Buffer
	_ = xml.EscapeText(&esc, []byte(cxw))
	rightProgram = strings.Contains(strings.ToLower(text), strings.ToLower(esc.String()))
	return onBattery, rightProgram
}

func schtasksDeleteArgs() []string {
	return []string{"/Delete", "/F", "/TN", taskName}
}

func schtasksQueryArgs() []string {
	return []string{"/Query", "/TN", taskName}
}

func schtasksQueryXMLArgs() []string {
	return []string{"/Query", "/TN", taskName, "/XML"}
}
