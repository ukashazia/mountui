# mountui

A terminal UI for mounting and unmounting block devices on Linux.

Instead of juggling `lsblk`, `blkid`, `mkdir`, and `mount` commands, mountui
shows your disks and partitions in a tree view and lets you mount or unmount
them with a keystroke.

```
NAME            FSTYPE  LABEL           MOUNTPOINT            SIZE    USE%
sda                                                           500.1G  TEAM TM8FPK500G
  ├─sda1        ext4    root            /                     100.0G  45%
  ├─sda2        ext4    home            /home                 350.0G  72%
  └─sda3        swap                    -                     16.0G
nvme0n1                                                       256.1G  APPLE SSD AP0256M
> └─nvme0n1p1   ext4    data            /mnt/data             256.0G  23%

[j/k] move  [m] mount  [U] unmount  [r] refresh  [q] quit
```

## Install

Requires Go 1.21 or later.

```
go install github.com/ukashazia/mountui@latest
```

Or build from source:

```
git clone https://github.com/ukashazia/mountui.git
cd mountui
go build -o mountui .
```

## Usage

Mounting and unmounting require root privileges:

```
sudo mountui
```

### Keybindings

| Key       | Action                          |
|-----------|---------------------------------|
| j / k     | Move cursor down / up           |
| g / Home  | Jump to first device            |
| G / End   | Jump to last device             |
| m         | Mount selected device           |
| U         | Unmount selected device         |
| r         | Refresh device list             |
| q         | Quit                            |

When mounting, you'll be prompted for a mount point. The default is
`/mnt/<device>`. If the directory doesn't exist, mountui will offer to create
it for you.

## How it works

mountui reads directly from the Linux filesystem interfaces -- no shelling out
to external programs.

- **Device discovery** -- `/sys/class/block` for device enumeration and
  partition hierarchy.
- **Filesystem detection** -- The udev runtime database at
  `/run/udev/data/b<major>:<minor>` provides filesystem type, label, and
  hardware model. Falls back to reading magic bytes from the device for
  environments where udev data isn't available (containers, early boot).
- **Mount status** -- `/proc/mounts` for current mount points, `statfs(2)` for
  usage statistics.
- **Mount/unmount** -- Direct `mount(2)` and `umount(2)` syscalls via
  `golang.org/x/sys/unix`.

Supported filesystem signatures for magic byte fallback: ext2/3/4, FAT16,
FAT32, NTFS, exFAT, and btrfs. When udev data is available (the common case
on any standard Linux install), all filesystem types that udev recognizes are
supported.

Virtual devices (loop, ram, zram, device-mapper) are filtered out of the
display to reduce noise.

## Requirements

- Linux (uses Linux-specific interfaces)
- Root access for mount/unmount operations
- udev (for filesystem and hardware identification; works without it, but with
  reduced information)

## License

MIT
