package main

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
	"golang.org/x/sys/unix"
)

var errMountPointNotExist = errors.New("mount point does not exist")

type blockDevice struct {
	Name          string
	IsPartition   bool
	Parent        string
	PartitionName string
	Model         string
	Mountpoint    string
	FSType        string
	Size          uint64
	Used          uint64
}

type inputFor int

const (
	mountPointInput inputFor = iota
	confirmCreateInput

	inputModesCount
)

type inputField struct {
	label string
	value string
}

type model struct {
	devices     []blockDevice
	cursor      int
	inputMode   bool
	inputValues []inputField
	inputFor    inputFor
	statusMsg   string
	statusIsErr bool
}

func main() {
	devs, err := listBlockDevices()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	updateMountStatus(devs)

	initialCursor := 0
	m := model{
		devices:     devs,
		inputValues: make([]inputField, inputModesCount),
	}
	for i := range devs {
		if m.isMountable(i) {
			initialCursor = i
			break
		}
	}
	m.cursor = initialCursor

	p := tea.NewProgram(m)
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

const blockDevicesPath = "/sys/class/block"
const procMountsFile = "/proc/mounts"
const defaultMountPoint = "/mnt/"

func listBlockDevices() ([]blockDevice, error) {
	blockDevicesDir, err := os.ReadDir(blockDevicesPath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", blockDevicesPath, err)
	}

	var devs []blockDevice

	for _, device := range blockDevicesDir {
		deviceName := device.Name()

		if isNoiseDevice(deviceName) {
			continue
		}

		devicePath := filepath.Join(blockDevicesPath, deviceName)
		link, err := filepath.EvalSymlinks(devicePath)
		if err != nil {
			continue
		}

		isPart := false
		parent := ""
		if _, err := os.Stat(filepath.Join(link, "partition")); err == nil {
			isPart = true
			parent = filepath.Base(filepath.Dir(link))
		}

		dev := blockDevice{
			Name:        deviceName,
			IsPartition: isPart,
			Parent:      parent,
		}

		if udev := readUdevInfo(deviceName); udev != nil {
			dev.FSType = udev["ID_FS_TYPE"]
			dev.PartitionName = udev["ID_FS_LABEL"]
			if model := udev["ID_MODEL"]; model != "" {
				dev.Model = strings.ReplaceAll(model, "_", " ")
			}
		}

		devs = append(devs, dev)
	}
	return devs, nil
}

// drop the useless/irrelevant devices
// no need to pollute teh list
var noiseDevicePrefixes = []string{"loop", "ram", "zram", "dm-"}

func isNoiseDevice(name string) bool {
	for _, prefix := range noiseDevicePrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func readUdevInfo(name string) map[string]string {
	devFilePath := filepath.Join(blockDevicesPath, name, "dev")
	data, err := os.ReadFile(devFilePath)
	if err != nil {
		return nil
	}

	majorMinor := strings.TrimSpace(string(data))

	udevPath := filepath.Join("/run/udev/data", "b"+majorMinor)
	udevFile, err := os.Open(udevPath)
	if err != nil {
		return nil
	}
	defer udevFile.Close()

	/* example output of udevFile:
		❯ cat /run/udev/data/b259:0
	S:disk/by-path/pci-0000:02:00.0-nvme-1
	S:disk/by-diskseq/2
	S:disk/by-id/nvme-APPLE_SSD_AP0256M_C029324001BM5CL19
	S:disk/by-id/nvme-APPLE_SSD_AP0256M_C029324001BM5CL19_1
	S:disk/by-id/nvme-nvme.106b-43303239333234303031424d35434c3139-4150504c4520535344204150303235364d-00000001
	I:118460865
	E:ID_SERIAL_SHORT=C029324001BM5CL19
	E:ID_WWN=nvme.106b-43303239333234303031424d35434c3139-4150504c4520535344204150303235364d-00000001
	E:ID_MODEL=APPLE SSD AP0256M
	E:ID_REVISION=1310
	E:ID_NSID=1
	E:ID_SERIAL=APPLE_SSD_AP0256M_C029324001BM5CL19_1
	E:ID_PATH=pci-0000:02:00.0-nvme-1
	E:ID_PATH_TAG=pci-0000_02_00_0-nvme-1
	E:ID_PART_TABLE_UUID=93ace024-d742-45ff-b1d5-6f4f80c97ce8
	E:ID_PART_TABLE_TYPE=gpt
	G:systemd
	Q:systemd
	V:1
	*/

	props := make(map[string]string)
	scanner := bufio.NewScanner(udevFile)
	for scanner.Scan() {
		line := scanner.Text()

		if !strings.HasPrefix(line, "E:") {
			continue
		}
		k, v, found := strings.Cut(line[2:], "=")
		if found {
			props[k] = v
		}
	}

	if err := scanner.Err(); err != nil {
		log.Fatal(err)
	}

	return props
}

func updateMountStatus(devs []blockDevice) {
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

func getMounts() map[string]string {
	f, err := os.Open(procMountsFile)
	if err != nil {
		return nil
	}
	defer f.Close()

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

func updateFsStats(dev *blockDevice) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dev.Mountpoint, &stat); err != nil {
		return
	}
	dev.Size = stat.Blocks * uint64(stat.Bsize)
	dev.Used = (stat.Blocks - stat.Bfree) * uint64(stat.Bsize)
}

func updateDeviceSize(dev *blockDevice) {
	data, err := os.ReadFile(filepath.Join(blockDevicesPath, dev.Name, "size"))
	if err != nil {
		return
	}

	blocks, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return
	}

	dev.Size = uint64(blocks * 512)
}

func mountDevice(dev blockDevice, target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("no mount path entered")
	}
	if _, err := os.Stat(target); os.IsNotExist(err) {
		return "", errMountPointNotExist
	}

	source := "/dev/" + dev.Name
	fsType := dev.FSType
	if fsType == "" {
		fsType = detectFSType(source)
	}
	if fsType == "" {
		return "", fmt.Errorf("could not detect filesystem type for %s", source)
	}

	if err := unix.Mount(source, target, fsType, 0, ""); err != nil {
		return "", fmt.Errorf("mount %s to %s failed: %v", source, target, err)
	}
	return fmt.Sprintf("Mounted %s at %s (%s)", dev.Name, target, fsType), nil
}

func unmountDevice(dev blockDevice) string {
	if err := unix.Unmount(dev.Mountpoint, 0); err != nil {
		return fmt.Sprintf("Failed to unmount %s: %v", dev.Mountpoint, err)
	}
	return fmt.Sprintf("Unmounted %s from %s", dev.Name, dev.Mountpoint)
}

func createMountPoint(path string) error {
	return os.MkdirAll(path, 0755)
}

func detectFSType(dev string) string {
	base := filepath.Base(dev)

	// primary: read from udev
	if udev := readUdevInfo(base); udev != nil {
		if fsType := udev["ID_FS_TYPE"]; fsType != "" {
			return fsType
		}
	}

	// fallback
	return probeFSMagic(dev)
}

// probeFSMagic reads the first 4096 bytes of a block device and checks
// for known filesystem magic signatures. this could be extended to accomodate other fs
func probeFSMagic(dev string) string {
	f, err := os.Open(dev)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf := make([]byte, 4096)
	n, err := f.Read(buf)
	if err != nil || n < 1088 {
		return ""
	}

	// ext2/ext3/ext4: magic 0xEF53 at offset 1080 (little-endian: 0x53, 0xEF)
	if buf[1080] == 0x53 && buf[1081] == 0xEF {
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

// boring ui stuff sturts here :D

var (
	wDev   = 16
	wFS    = 8
	wLabel = 16
	wMount = 22
	wSize  = 8
	wUse   = 6

	bold    = lipgloss.NewStyle().Bold(true)
	dim     = lipgloss.NewStyle().Faint(true)
	reverse = lipgloss.NewStyle().Reverse(true)
)

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if m.inputMode {
			return m.handleInputMode(msg)
		}
		return m.handleNormalMode(msg)
	}
	return m, nil
}

func (m model) handleInputMode(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		return m.handleInputSubmit()
	case "esc":
		return m.handleInputCancel()
	default:
		processKeyInput(m.inputValues, m.inputFor, msg)
	}
	return m, nil
}

func (m model) handleInputSubmit() (tea.Model, tea.Cmd) {
	if m.inputFor == confirmCreateInput {
		answer := strings.TrimSpace(m.inputValues[confirmCreateInput].value)
		if answer != "yes" {
			m.statusMsg = "Mount cancelled"
			m.statusIsErr = false
			m.inputMode = false
			m.inputValues = make([]inputField, inputModesCount)
			return m, nil
		}
		if err := createMountPoint(m.inputValues[mountPointInput].value); err != nil {
			m.statusMsg = err.Error()
			m.statusIsErr = true
			m.inputMode = false
			m.inputValues = make([]inputField, inputModesCount)
			return m, nil
		}
	}

	target := strings.TrimSpace(m.inputValues[mountPointInput].value)
	statusMsg, err := mountDevice(m.devices[m.cursor], target)

	if errors.Is(err, errMountPointNotExist) {
		m.inputFor = confirmCreateInput
		m.inputValues[m.inputFor].label = "Mount point doesn't exist. Type 'yes' to create it:"
	} else if err != nil {
		m.statusMsg = err.Error()
		m.statusIsErr = true
		m.inputMode = false
		m.inputValues = make([]inputField, inputModesCount)
	} else {
		m.statusMsg = statusMsg
		m.statusIsErr = false
		m.inputMode = false
		m.inputValues = make([]inputField, inputModesCount)
		m.refreshDevices()
	}
	return m, nil
}

func (m model) handleInputCancel() (tea.Model, tea.Cmd) {
	if m.inputFor > 0 {
		m.inputFor--
		m.inputValues[m.inputFor+1].value = ""
	} else {
		m.inputMode = false
		m.inputValues = make([]inputField, inputModesCount)
	}
	return m, nil
}

func processKeyInput(values []inputField, target inputFor, msg tea.KeyMsg) {
	key := msg.String()
	if len(key) == 1 {
		values[target].value += key
	} else if key == "backspace" && len(values[target].value) > 0 {
		values[target].value = values[target].value[:len(values[target].value)-1]
	}
}

func (m model) isMountable(idx int) bool {
	d := m.devices[idx]
	if d.IsPartition {
		return true
	}
	return len(m.partitionsOf(d.Name)) == 0
}

// re-scans block devices and mount status updating the model in place.
func (m *model) refreshDevices() {
	devs, err := listBlockDevices()
	if err != nil {
		return
	}
	updateMountStatus(devs)
	m.devices = devs

	if m.cursor >= len(m.devices) {
		m.cursor = len(m.devices) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if len(m.devices) > 0 && !m.isMountable(m.cursor) {
		for i := m.cursor; i < len(m.devices); i++ {
			if m.isMountable(i) {
				m.cursor = i
				return
			}
		}
		for i := m.cursor; i >= 0; i-- {
			if m.isMountable(i) {
				m.cursor = i
				return
			}
		}
	}
}

func (m model) handleNormalMode(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "up", "k":
		for i := m.cursor - 1; i >= 0; i-- {
			if m.isMountable(i) {
				m.cursor = i
				break
			}
		}
	case "down", "j":
		for i := m.cursor + 1; i < len(m.devices); i++ {
			if m.isMountable(i) {
				m.cursor = i
				break
			}
		}
	case "g", "home":
		for i := 0; i < len(m.devices); i++ {
			if m.isMountable(i) {
				m.cursor = i
				break
			}
		}
	case "G", "end":
		for i := len(m.devices) - 1; i >= 0; i-- {
			if m.isMountable(i) {
				m.cursor = i
				break
			}
		}
	case "m":
		dev := m.devices[m.cursor]
		if dev.Mountpoint != "" {
			m.statusMsg = dev.Name + " is already mounted at " + dev.Mountpoint
			m.statusIsErr = false
			break
		}
		m.inputMode = true
		m.inputFor = mountPointInput
		m.statusMsg = ""
		m.inputValues[mountPointInput].value = filepath.Join(defaultMountPoint, dev.Name)
		m.inputValues[mountPointInput].label = fmt.Sprintf("Mount /dev/%s to:", dev.Name)
	case "U":
		dev := m.devices[m.cursor]
		if dev.Mountpoint != "" {
			m.statusMsg = unmountDevice(dev)
			m.statusIsErr = strings.Contains(strings.ToLower(m.statusMsg), "fail")
			m.refreshDevices()
		} else {
			m.statusMsg = dev.Name + " is not mounted"
			m.statusIsErr = false
		}
	case "r":
		m.refreshDevices()
		m.statusMsg = "Refreshed"
		m.statusIsErr = false
	}
	return m, nil
}

func pad(s string, width int) string {
	w := runewidth.StringWidth(s)
	if w >= width {
		return runewidth.Truncate(s, width, "")
	}
	return s + strings.Repeat(" ", width-w)
}

func (m model) View() string {
	if m.inputMode {
		return m.viewInput()
	}
	return m.viewTable()
}

func (m model) viewInput() string {
	var sb strings.Builder

	sb.WriteString(bold.Render(m.inputValues[m.inputFor].label) + "\n")
	sb.WriteString("> " + m.inputValues[m.inputFor].value + "_\n\n")
	sb.WriteString(dim.Render("[enter] confirm  [esc] cancel") + "\n")

	return sb.String()
}

func (m model) viewTable() string {
	var sb strings.Builder

	if len(m.devices) == 0 {
		sb.WriteString(dim.Render("No block devices found.") + "\n\n")
		sb.WriteString(dim.Render("[r] refresh  [q] quit") + "\n")
		return sb.String()
	}

	hdr := pad("NAME", wDev) + pad("FSTYPE", wFS) + pad("LABEL", wLabel) + pad("MOUNTPOINT", wMount) + pad("SIZE", wSize) + pad("USE%", wUse)
	sb.WriteString(reverse.Render(hdr) + "\n")

	for i, d := range m.devices {
		if d.IsPartition && hasParent(d, m.devices) {
			continue
		}

		sb.WriteString(m.renderParentLine(d, i) + "\n")

		partitions := m.partitionsOf(d.Name)
		for pi, p := range partitions {
			isLast := pi == len(partitions)-1
			sb.WriteString(m.renderPartitionLine(p.dev, p.index, isLast) + "\n")
		}
	}

	sb.WriteString("\n" + dim.Render("[j/k] move  [m] mount  [U] unmount  [r] refresh  [q] quit") + "\n")

	if m.statusMsg != "" {
		if m.statusIsErr {
			sb.WriteString(bold.Render("error: ") + m.statusMsg + "\n")
		} else {
			sb.WriteString(m.statusMsg + "\n")
		}
	}

	return sb.String()
}

type partitionEntry struct {
	dev   blockDevice
	index int
}

func (m model) partitionsOf(parentName string) []partitionEntry {
	var parts []partitionEntry
	for i, d := range m.devices {
		if d.Parent == parentName {
			parts = append(parts, partitionEntry{dev: d, index: i})
		}
	}
	return parts
}

func (m model) renderParentLine(d blockDevice, idx int) string {
	selected := m.cursor == idx

	prefix := "  "
	if selected {
		prefix = "> "
	}
	nameStr := prefix + d.Name

	sizeStr := ""
	if d.Size > 0 {
		sizeStr = formatSize(d.Size)
	}

	line := pad(nameStr, wDev) + pad("", wFS) + pad("", wLabel) + pad("", wMount) + pad(sizeStr, wSize) + pad("", wUse)

	if d.Model != "" {
		line += " " + d.Model
	}

	if selected {
		return reverse.Render(line)
	}
	return bold.Render(line)
}

func (m model) renderPartitionLine(d blockDevice, idx int, isLast bool) string {
	selected := m.cursor == idx

	connector := "├─"
	if isLast {
		connector = "└─"
	}

	prefix := "  "
	if selected {
		prefix = "> "
	}
	nameStr := prefix + connector + d.Name

	mntStr := "-"
	if d.Mountpoint != "" {
		mntStr = d.Mountpoint
	}

	sizeStr := ""
	if d.Size > 0 {
		sizeStr = formatSize(d.Size)
	}
	useStr := ""
	if d.Mountpoint != "" && d.Size > 0 {
		pct := float64(d.Used) / float64(d.Size) * 100
		useStr = fmt.Sprintf("%.0f%%", pct)
	}

	line := pad(nameStr, wDev) + pad(d.FSType, wFS) + pad(d.PartitionName, wLabel) + pad(mntStr, wMount) + pad(sizeStr, wSize) + pad(useStr, wUse)

	if selected {
		return reverse.Render(line)
	}
	if d.Mountpoint == "" {
		return dim.Render(line)
	}
	return line
}

func hasParent(d blockDevice, devs []blockDevice) bool {
	for _, x := range devs {
		if x.Name == d.Parent {
			return true
		}
	}
	return false
}

func formatSize(bytes uint64) string {
	switch {
	case bytes >= 1e12:
		return fmt.Sprintf("%.1fT", float64(bytes)/1e12)
	case bytes >= 1e9:
		return fmt.Sprintf("%.1fG", float64(bytes)/1e9)
	case bytes >= 1e6:
		return fmt.Sprintf("%.1fM", float64(bytes)/1e6)
	default:
		return fmt.Sprintf("%dB", bytes)
	}
}
