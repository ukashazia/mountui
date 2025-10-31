package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/sys/unix"
)

var ErrMountPointDontExist = errors.New("mount point does not exist")

type BlockDevice struct {
	Name        string
	IsPartition bool
	Parent      string
	Mountpoint  string
	FSType      string
	Size        uint64
	Used        uint64
	Avail       uint64
}

type inputFor int

const (
	mountPoint inputFor = iota
	confirmCreateMountPoint

	inputModesCount
)

type inputField struct {
	label string
	value string
}

type model struct {
	devices     []BlockDevice
	cursor      int
	inputMode   bool
	inputValues []inputField

	inputFor inputFor

	statusMsg string
}

func main() {
	devs := listBlockDevices()
	updateMountStatus(devs)

	p := tea.NewProgram(model{
		devices:     devs,
		inputValues: make([]inputField, inputModesCount),
	})
	if _, err := p.Run(); err != nil {
		panic(err)
	}
}

func listBlockDevices() []BlockDevice {
	entries, err := os.ReadDir("/sys/class/block")
	if err != nil {
		panic(err)
	}
	var devs []BlockDevice

	for _, e := range entries {
		name := e.Name()
		link, _ := filepath.EvalSymlinks("/sys/class/block/" + name)

		isPart := false
		parent := ""
		if _, err := os.Stat(filepath.Join(link, "partition")); err == nil {
			isPart = true
			parent = filepath.Base(filepath.Dir(link))
		}

		devs = append(devs, BlockDevice{
			Name:        name,
			IsPartition: isPart,
			Parent:      parent,
			Mountpoint:  "",
		})
	}
	return devs
}

func updateMountStatus(devs []BlockDevice) {
	mounts := getMounts()

	for i := range devs {
		dev := &devs[i]
		devPath := "/dev/" + dev.Name

		if mnt, ok := mounts[devPath]; ok {
			dev.Mountpoint = mnt
			updateFsStats(dev)
		} else {
			dev.Mountpoint = ""
			updateDeviceSize(dev)
		}

		if dev.FSType == "" {
			dev.FSType = detectFSType(devPath)
		}
	}
}

// for mounted filesystems: populate free/avail/used
func updateFsStats(dev *BlockDevice) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dev.Mountpoint, &stat); err != nil {
		return
	}
	dev.Size = stat.Blocks * uint64(stat.Bsize)
	dev.Avail = stat.Bavail * uint64(stat.Bsize)
	dev.Used = (stat.Blocks - stat.Bfree) * uint64(stat.Bsize)
}

// for unmounted block devices: approximate total size via /sys
func updateDeviceSize(dev *BlockDevice) {
	sizeFile := filepath.Join("/sys/class/block", dev.Name, "size")
	data, err := os.ReadFile(sizeFile)
	if err != nil {
		return
	}
	// each block is usually 512 bytes
	var blocks uint64
	fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &blocks)
	dev.Size = blocks * 512
}

func getMounts() map[string]string {
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return nil
	}
	defer func() {
		err := f.Close()
		if err != nil {
			return
		}
	}()

	mounts := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 {
			mounts[fields[0]] = fields[1]
		}
	}
	return mounts
}

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch {
		case m.inputMode:
			switch msg.String() {
			case "enter":

				target := strings.TrimSpace(m.inputValues[confirmCreateMountPoint].value)
				if m.inputFor == confirmCreateMountPoint &&
					target == "yes" {

					err := createMountPoint(m.inputValues[mountPoint].value)
					if err != nil {
						m.statusMsg = err.Error()
						m.inputFor = mountPoint
						m.inputValues[confirmCreateMountPoint].value = ""
					}
				}

				target = strings.TrimSpace(m.inputValues[mountPoint].value)
				statusMsg, err := mountDevice(m.devices[m.cursor], target)

				if errors.Is(err, ErrMountPointDontExist) {
					m.inputFor = confirmCreateMountPoint
					m.inputValues[m.inputFor].label = "Mountpoint doesn't exist, type 'yes' to create it and retry mount"

				} else {
					m.statusMsg = statusMsg
					m.inputMode = false
					m.inputValues = make([]inputField, inputModesCount)
					updateMountStatus(m.devices)
				}

			case "esc":

				if m.inputFor == 0 {
					m.inputMode = false
					m.inputFor = mountPoint
					m.inputValues = make([]inputField, inputModesCount)
				} else if m.inputFor > 0 {
					m.inputFor = m.inputFor - 1
				}

			default:
				input(m, msg, m.inputFor)
			}
			return m, nil

		default:
			switch msg.String() {
			case "ctrl+c", "q":
				return m, tea.Quit
			case "up", "k":
				if m.cursor > 0 {
					m.cursor--
				}
			case "down", "j":
				if m.cursor < len(m.devices)-1 {
					m.cursor++
				}
			case "m":
				m.inputMode = true
				m.inputFor = mountPoint
				m.statusMsg = ""
				m.inputValues[mountPoint].value = filepath.Join("/mnt", m.devices[m.cursor].Name)
				m.inputValues[m.inputFor].label = fmt.Sprintf("Mount %s — enter mountpoint:", m.devices[m.cursor].Name)

			case "U":
				device := m.devices[m.cursor]
				if device.Mountpoint != "" {
					m.statusMsg = unmountDevice(m.devices[m.cursor])
					updateMountStatus(m.devices)
				}
			}
		}
	}
	return m, nil
}

func input(m model, msg tea.KeyMsg, target inputFor) {
	if len(msg.String()) == 1 {
		m.inputValues[target].value += msg.String()
	} else if msg.String() == "backspace" && len(m.inputValues[target].value) > 0 {
		m.inputValues[target].value = m.inputValues[target].value[:len(m.inputValues[target].value)-1]
	}
}

type colsT func() []string

func cols(cols ...string) colsT {
	return func() []string {
		return cols
	}
}

type stylesT func() []lipgloss.Style

func styles(styles ...lipgloss.Style) stylesT {
	return func() []lipgloss.Style {
		return styles
	}
}

func renderRow(cols colsT, styles stylesT) string {
	c := cols()
	s := styles()

	cLen := len(c)
	sLen := len(s)

	if sLen > 0 {

		if cLen > sLen {
			i := sLen

			for i < cLen {
				s = append(s, s[sLen-1])
				i++
			}
		}

		if cLen < sLen {
			s = s[:cLen-1]
		}

		rendered := make([]string, cLen)
		for i, col := range c {
			rendered[i] = s[i].Render(col)
		}
		return lipgloss.JoinHorizontal(lipgloss.Top, rendered...)
	}

	return lipgloss.JoinHorizontal(lipgloss.Top, c...)
}

func (m model) View() string {
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63")).Render("Detected Block Devices")

	header := renderRow(
		cols("devices", "fs", "status", "Total", "Free"),
		styles(
			lipgloss.NewStyle().Width(10),
			lipgloss.NewStyle().Width(10),
			lipgloss.NewStyle().Width(15),
			lipgloss.NewStyle().Width(10),
			lipgloss.NewStyle().Width(10),
		))

	header = lipgloss.NewStyle().PaddingLeft(2).Background(lipgloss.Color("#ffffff")).Foreground(lipgloss.Color("#000000")).Render(header)

	statusOK := lipgloss.NewStyle().Foreground(lipgloss.Color("46"))
	statusErr := lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	statusInfo := lipgloss.NewStyle().Foreground(lipgloss.Color("220"))
	helpStyle := lipgloss.NewStyle().Faint(true)

	cursor := lipgloss.NewStyle().Foreground(lipgloss.Color("212"))

	if m.inputMode {
		label := lipgloss.NewStyle().Bold(true).Render(m.inputValues[m.inputFor].label)
		return fmt.Sprintf("%s\n> %s\n\n(Enter = mount, Esc = cancel)\n",
			label, cursor.Render(m.inputValues[m.inputFor].value))
	}

	var sb strings.Builder
	sb.WriteString(title + "\n\n")
	sb.WriteString(header + "\n\n")

	for i, d := range m.devices {
		if d.IsPartition && hasParent(d, m.devices) {
			continue
		}

		// print parent
		line := renderDeviceLine(d, "", m.cursor == i, true)
		sb.WriteString(line + "\n")

		// print its partitions indented
		for i, p := range m.devices {
			if p.Parent == d.Name {
				line = renderDeviceLine(p, "   └─", m.cursor == i, false)
				sb.WriteString(line + "\n")
			}
		}
	}

	sb.WriteString("\n" + helpStyle.Render("↑/↓ move, m mount, U unmount, q quit") + "\n")

	if m.statusMsg != "" {
		msg := m.statusMsg
		switch {
		case strings.Contains(strings.ToLower(msg), "fail"):
			msg = statusErr.Render(msg)
		case strings.Contains(strings.ToLower(msg), "mounted"), strings.Contains(strings.ToLower(msg), "unmounted"):
			msg = statusOK.Render(msg)
		default:
			msg = statusInfo.Render(msg)
		}
		sb.WriteString("\n" + msg + "\n")
	}

	return sb.String()
}

func hasParent(d BlockDevice, devs []BlockDevice) bool {
	for _, x := range devs {
		if x.Name == d.Parent {
			return true
		}
	}
	return false
}

func renderDeviceLine(d BlockDevice, prefix string, selected bool, parent bool) string {

	mounted := lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Width(15)

	fsStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("111")).Width(10).Padding(0, 1)
	sizeStyle := lipgloss.NewStyle().Faint(true).Width(10)

	cursor := lipgloss.NewStyle().Foreground(lipgloss.Color("212"))

	mnt := mounted.Render("(unmounted)")
	if d.Mountpoint != "" {
		mounted = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Width(15)
		mnt = mounted.Render(d.Mountpoint)
	}

	fs := ""
	fsType := d.FSType
	fs = fsStyle.Render(fsType)

	totalSize := ""
	if d.Size > 0 {
		totalSize = fmt.Sprintf("%.1fG", float64(d.Size)/1e9)
	}

	availSize := ""
	if d.Mountpoint != "" && d.Avail > 0 {
		availSize = fmt.Sprintf("%.1fG", float64(d.Avail)/1e9)
	}

	line := ""
	if parent {
		line = renderRow(cols(prefix, d.Name), styles(
			lipgloss.NewStyle(),
			lipgloss.NewStyle(),
		))
	} else {
		line = renderRow(cols(prefix, d.Name, fs, mnt, totalSize, availSize), styles(
			lipgloss.NewStyle(),
			lipgloss.NewStyle(),
			fsStyle,
			mounted,
			sizeStyle,
			sizeStyle,
		))
	}

	if selected && !parent {
		line = cursor.Render("> ") + line
	} else {
		line = "  " + line
	}
	return line
}

func mountDevice(dev BlockDevice, target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("no target path entered")
	}
	if _, err := os.Stat(target); os.IsNotExist(err) {
		return "", ErrMountPointDontExist
	}

	source := "/dev/" + dev.Name
	fsType := detectFSType(source)
	if fsType == "" {
		return "", fmt.Errorf("could not detect filesystem type for %s", source)
	}

	err := unix.Mount(source, target, fsType, 0, "")
	if err != nil {
		return "", fmt.Errorf("mount failed mounting %s to %s: %v", source, target, err)
	}
	return fmt.Sprintf("Mounted %s at %s (type: %s)", dev.Name, target, fsType), nil
}

func unmountDevice(dev BlockDevice) string {

	err := unix.Unmount(dev.Mountpoint, 0)

	if err != nil {
		return fmt.Sprintf("Failed unmounting %s: %v", dev.Mountpoint, err)
	}

	return fmt.Sprintf("Unmounted %s monted at %s", dev.Name, dev.Mountpoint)
}

func createMountPoint(path string) error {

	err := os.MkdirAll(path, 0400)
	if err != nil {
		return err
	}

	return nil
}

func detectFSType(dev string) string {
	base := filepath.Base(dev)

	// try /sys/class/block/<dev>/uevent first
	uevent := filepath.Join("/sys/class/block", base, "uevent")
	if data, err := os.ReadFile(uevent); err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			if after, ok := strings.CutPrefix(line, "ID_FS_TYPE="); ok {
				return after
			}
		}
	}

	// manual probe
	f, err := os.Open(dev)
	if err != nil {
		return ""
	}
	defer func() {
		err := f.Close()
		if err != nil {
			return
		}
	}()

	buf := make([]byte, 4096)
	if _, err := f.Read(buf); err != nil {
		return ""
	}

	if string(buf[1080:1088]) == "\x53\xef" {
		return "ext4"
	}

	if string(buf[82:90]) == "FAT32   " || string(buf[54:62]) == "FAT16   " {
		return "vfat"
	}

	if string(buf[3:8]) == "NTFS " {
		return "ntfs3"
	}

	if string(buf[3:11]) == "EXFAT   " {
		return "exfat"
	}

	if string(buf[0x40:0x48]) == "_BHRfS_M" {
		return "btrfs"
	}

	return ""
}
