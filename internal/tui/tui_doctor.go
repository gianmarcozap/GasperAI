package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type doctorViewReport struct {
	Binary struct {
		Executable string `json:"executable"`
		Resolved   string `json:"resolved"`
	} `json:"binary"`
	Version string `json:"version"`
	Config  struct {
		Valid          bool   `json:"valid"`
		DefaultProfile string `json:"default_profile"`
		Host           string `json:"host"`
		Error          string `json:"error"`
	} `json:"config"`
	Sync struct {
		Status         string   `json:"status"`
		PendingUpdates []string `json:"pending_updates"`
	} `json:"sync"`
	Hosts []struct {
		Host        string `json:"host"`
		Status      string `json:"status"`
		Version     string `json:"version"`
		Executable  string `json:"executable"`
		Remediation string `json:"remediation"`
	} `json:"hosts"`
	Healthy bool `json:"healthy"`
}

func (m *tuiModel) loadDoctorView(probe bool) {
	m.doctorReport = nil
	m.doctorErr = ""
	m.doctorProbed = probe
	var buf bytes.Buffer
	_, err := runDoctorJSON(m.root, probe, &buf)
	raw := strings.TrimSpace(buf.String())
	if raw == "" && err != nil {
		m.doctorErr = err.Error()
		return
	}
	var rep doctorViewReport
	if uErr := json.Unmarshal([]byte(raw), &rep); uErr != nil {
		if err != nil {
			m.doctorErr = err.Error()
		} else {
			m.doctorErr = uErr.Error()
		}
		return
	}
	m.doctorReport = &rep
}

func (m tuiModel) updateDoctor(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "r":
		m.loadDoctorView(false)
		m.statusMsg = "Doctor diagnostics refreshed."
		m.statusErr = false
	case "p":
		m.loadDoctorView(true)
		m.statusMsg = "Doctor live probe completed."
		m.statusErr = false
	}
	return m, nil
}

func (m tuiModel) renderDoctor(s tuiStyles) string {
	var topRows []string
	topRows = append(topRows, s.section.Render("Doctor & Host Diagnostics"))
	if m.doctorErr != "" {
		topRows = append(topRows, s.errBanner.Render(m.doctorErr))
		return s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, topRows...))
	}
	if m.doctorReport == nil {
		topRows = append(topRows, s.muted.Render("No diagnostic report loaded. Press r to run doctor."))
		return s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, topRows...))
	}
	rep := m.doctorReport
	healthLine := s.okBanner.Render("Status: HEALTHY")
	if !rep.Healthy {
		healthLine = s.errBanner.Render("Status: ISSUES DETECTED")
	}
	if m.doctorProbed {
		healthLine += "  " + s.badge.Render("live probe")
	}
	topRows = append(topRows,
		healthLine,
		s.normal.Render("Binary:          "+rep.Binary.Resolved),
		s.normal.Render(fmt.Sprintf("Workspace cfg:   profile=%s  host=%s", rep.Config.DefaultProfile, rep.Config.Host)),
		s.normal.Render("Sync status:     "+rep.Sync.Status),
	)
	if len(rep.Sync.PendingUpdates) > 0 {
		topRows = append(topRows, s.selected.Render("Pending sync:    "+strings.Join(rep.Sync.PendingUpdates, ", ")))
	}

	var hostRows []string
	hostRows = append(hostRows, s.section.Render("Installed AI Hosts"))
	for _, h := range rep.Hosts {
		st := s.okBanner.Render(h.Status)
		if h.Status != "ready" {
			st = s.errBanner.Render(h.Status)
		}
		ver := h.Version
		if ver == "" {
			ver = "—"
		}
		hostRows = append(hostRows, fmt.Sprintf("  %-13s %s  (%s)", h.Host, st, ver))
		if h.Remediation != "" {
			hostRows = append(hostRows, s.muted.Render("    fix: "+h.Remediation))
		}
	}

	return lipgloss.JoinVertical(
		lipgloss.Left,
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, topRows...)),
		s.panel.Render(lipgloss.JoinVertical(lipgloss.Left, hostRows...)),
	)
}
