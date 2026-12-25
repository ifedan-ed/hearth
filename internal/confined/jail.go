package confined

// The jail: confinement from inside for a program that does not confine
// itself (the typst compiler). hearth-image confines
// itself once it starts (Landlock and seccomp, imageops/src/sandbox.rs),
// and hearth-pdf runs with the limits only (confined.go says why); typst is someone else's program, run as its release
// binary, so Hearth puts the same walls around it before it starts.
//
// How: the runner starts the jail program (cmd/hearth-jail, a small
// static binary of its own; Jail.Program) with the job's rules on its
// command line. JailMain confines the thread it is on (no_new_privs,
// Landlock, seccomp) and execve's the program from that thread. A
// confinement set on a thread is inherited by the program that thread
// executes, and nothing of the jail survives the execve, so the program
// starts already confined and never runs a single instruction outside.
//
// Why a program of its own rather than Hearth's binary re-executed under
// another name (as before 2026-11-25): Go runs every imported package's
// init before main, and the server imports hundreds; they cost about 13
// ms before the jail could even start, on every compile. hearth-jail
// imports only this package's few dependencies and starts in about 1 ms.
// The confinement itself is the same code.
//
// The same program has a limits-only mode (limitsArgs) for the engines
// that confine themselves: it sets the memory and file-size limits and
// executes the engine, so every engine's limits are set the same way and
// before its first instruction.
//
// What holds (the kernel decides how much of Landlock it has; at least
// its first version is required, or the jail refuses to start the
// program at all):
//   - files: read and write inside the job's folder only; read only the
//     folders and files named in Jail.Read and the job's own Dir.AllowRead
//     (the bundled fonts, or just the font files one compile needs); list
//     the folders in Dir.AllowList without reading what they hold; execute
//     only the program itself. Everything else on the machine (other people's
//     files, Hearth's data, /etc, /proc of other processes) is refused by
//     the kernel, whatever path the program builds.
//   - network: every socket call fails (seccomp), and TCP bind and
//     connect are refused by Landlock as well where the kernel has it.
//   - processes: no fork or vfork, clone only for threads, no ptrace or
//     reading other processes' memory, no mounting, namespaces, BPF,
//     kernel modules, keyrings or io_uring.

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Jail asks the runner to confine a program that does not confine
// itself.
type Jail struct {
	// Program is the jail program (cmd/hearth-jail; the image ships it
	// beside /hearth). It must exist: New refuses to start without it.
	Program string
	// Read lists folders or files (absolute) every job may read besides
	// its job folder: fonts, never data.
	Read []string
}

// jailName is the jail program's argv[0], for ps and its messages.
const jailName = "hearth-jail"

// jailArgs is the jail's command line: the job folder, the paths it may
// read and the folders it may list, the program, then the program's own
// arguments.
//
// The limits travel on it too: the jail sets them on itself just before
// the execve (setLimits, setIdle).
func jailArgs(root string, read, list []string, lim limits, prog string, args []string) []string {
	out := append([]string{jailName, "root=" + root}, lim.args()...)
	for _, r := range read {
		out = append(out, "read="+r)
	}
	for _, l := range list {
		out = append(out, "list="+l)
	}
	out = append(out, "exec="+prog, "--")
	return append(out, args...)
}

// limitsMode is the first word of the jail program's limits-only line.
const limitsMode = "limits"

// limitsArgs is the jail program's line in its limits-only mode, for the
// engines it does not confine (hearth-pdf, hearth-image): it only sets
// the limits and executes the program, so the limits are in force before
// the program's first instruction.
//
// Why a program in between at all: Go's os/exec has no hook between fork
// and exec, and rlimits belong to the whole process, so they cannot be
// set for one child from the server. Setting them after Start with
// prlimit (as before 2026-11-27) left a window in which the program ran
// unlimited: a shell that started awk before the prlimit landed passed
// the limit to nobody, and TestMemoryLimitStopsTheProgram failed under
// load. The cost is one small static program's start: about 5 ms more
// per job measured at a load of 60 (2026-11-27), against about 35 ms for
// hearth-image's own start.
func limitsArgs(lim limits, prog string, args []string) []string {
	out := append(append([]string{jailName, limitsMode}, lim.args()...), "exec="+prog, "--")
	return append(out, args...)
}

// limits are what the jail program sets on itself before the execve:
// the memory and file-size limits (0: none) and the idle priority.
type limits struct {
	memMB, fileMB int
	idle          bool
}

// args are the limits as words of the jail's line.
func (l limits) args() []string {
	out := []string{"data=" + strconv.Itoa(l.memMB), "fsize=" + strconv.Itoa(l.fileMB)}
	if l.idle {
		out = append(out, "idle=1")
	}
	return out
}

// jailLine is what the jail program was told (jailArgs or limitsArgs).
type jailLine struct {
	// limitsOnly: limitsArgs' line; nothing is confined, root, read and
	// list are refused.
	limitsOnly bool
	root, prog string
	read, list []string
	limits
	args []string
}

// parseJailLine reads jailArgs' or limitsArgs' line (without argv[0]).
func parseJailLine(argv []string) (jailLine, error) {
	var l jailLine
	if len(argv) > 0 && argv[0] == limitsMode {
		l.limitsOnly = true
		argv = argv[1:]
	}
	i := 0
	for ; i < len(argv) && argv[i] != "--"; i++ {
		k, v, _ := strings.Cut(argv[i], "=")
		switch k {
		case "root":
			l.root = v
		case "read":
			l.read = append(l.read, v)
		case "list":
			l.list = append(l.list, v)
		case "exec":
			l.prog = v
		case "data":
			l.memMB, _ = strconv.Atoi(v)
		case "fsize":
			l.fileMB, _ = strconv.Atoi(v)
		case "idle":
			l.idle = v == "1"
		default:
			return l, fmt.Errorf("unknown argument %q", argv[i])
		}
	}
	switch {
	case l.limitsOnly && (l.root != "" || l.read != nil || l.list != nil):
		// A limits-only line naming folders is a caller's mistake: it
		// would look confined and be not.
		return l, errors.New("usage: limits takes no root, read or list")
	case l.prog == "" || i == len(argv) || (!l.limitsOnly && l.root == ""):
		return l, errors.New("usage: root=DIR [read=PATH]... [list=DIR]... exec=PROGRAM -- ARGS, or limits [data=MB] [fsize=MB] exec=PROGRAM -- ARGS")
	}
	l.args = argv[i+1:]
	return l, nil
}

// JailMain is the jail program's whole work (cmd/hearth-jail): it parses
// jailArgs' or limitsArgs' line (without argv[0]), confines this thread
// (not in the limits-only mode), sets the limits and executes the
// program. It returns only when the program could not be started.
func JailMain(argv []string) error {
	l, err := parseJailLine(argv)
	if err != nil {
		return err
	}
	// Everything from here to the execve happens on this one thread: the
	// confinement is per thread, and the program inherits this thread's.
	runtime.LockOSThread()
	// The idle priority before the confinement: the filter that follows
	// refuses changing it, as it refuses everything a program has no use
	// for.
	if l.idle {
		if err := setIdle(); err != nil {
			return err
		}
	}
	if !l.limitsOnly {
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			return fmt.Errorf("no_new_privs: %w", err)
		}
		if err := landlock(l.root, l.read, l.list, l.prog); err != nil {
			return fmt.Errorf("landlock: %w", err)
		}
		if err := seccomp(); err != nil {
			return fmt.Errorf("seccomp: %w", err)
		}
	}
	// The limits last: nothing of the Go runtime runs after them but the
	// execve.
	if err := setLimits(l.memMB, l.fileMB); err != nil {
		return err
	}
	return syscall.Exec(l.prog, append([]string{l.prog}, l.args...), os.Environ())
}

// setLimits sets this process's memory (memMB) and file-size (fileMB)
// limits; 0 leaves one as it is. The program the execve starts inherits
// them, so they hold from its first instruction: the kernel checks even
// the program's own data and bss against the memory limit while loading
// it, and an execve it cannot fit fails.
//
// The memory limit is RLIMIT_DATA, not the address space: the jail is a
// Go program, whose runtime reserves far more address space than it uses
// (an address-space limit stopped it before the program ever ran), while
// the data limit counts only memory actually writable (the heap, anonymous
// mappings, thread stacks), which for the program after the execve is
// every allocation it makes. Files it maps to read are not counted, as
// they should not be.
//
// Neither limit asked for or not, a program that crashes writes no core
// file: that is its whole memory, somebody's document in it, up to the
// memory limit's size for each crash a hostile file can cause.
func setLimits(memMB, fileMB int) error {
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return fmt.Errorf("limit: %w", err)
	}
	for _, l := range []struct{ res, mb int }{{unix.RLIMIT_DATA, memMB}, {unix.RLIMIT_FSIZE, fileMB}} {
		if l.mb > 0 {
			lim := uint64(l.mb) << 20
			if err := unix.Setrlimit(l.res, &unix.Rlimit{Cur: lim, Max: lim}); err != nil {
				return fmt.Errorf("limit: %w", err)
			}
		}
	}
	return nil
}

// setIdle puts this thread, and so the program the execve starts and
// every thread it makes, at the idle priority: SCHED_IDLE runs it only
// on a processor nothing else wants, and nice 19 is for whatever reads
// only niceness (the kernel's I/O scheduler among them). Lowering one's
// own priority needs no privilege. Both are per thread on Linux, which
// is why JailMain holds this one thread from here to the execve.
func setIdle() error {
	if err := unix.SchedSetAttr(0, &unix.SchedAttr{Size: unix.SizeofSchedAttr, Policy: unix.SCHED_IDLE}, 0); err != nil {
		return fmt.Errorf("idle: %w", err)
	}
	if err := unix.Setpriority(unix.PRIO_PROCESS, 0, 19); err != nil {
		return fmt.Errorf("nice: %w", err)
	}
	return nil
}

// Landlock's access rights, by the version that brought them.
const (
	fsV1 = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	fsV2 = fsV1 | unix.LANDLOCK_ACCESS_FS_REFER
	fsV3 = fsV2 | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	fsV5 = fsV3 | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	// What may be done to a file (not a folder) in a rule.
	fileRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	readRights = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	netV4      = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
	scopeV6    = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
)

// landlock limits this thread's file access to root (everything), read
// (reading: a folder and all beneath it, or one file), list (a folder's
// names only: its files stay unreadable unless read names them) and prog
// (running it), and refuses TCP and signals to other processes where the
// kernel can.
func landlock(root string, read, list []string, prog string) error {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return fmt.Errorf("not available in this kernel (%w)", e)
	}
	var attr unix.LandlockRulesetAttr
	switch {
	case abi >= 5:
		attr.Handled_access_fs = fsV5
	case abi >= 3:
		attr.Handled_access_fs = fsV3
	case abi >= 2:
		attr.Handled_access_fs = fsV2
	default:
		attr.Handled_access_fs = fsV1
	}
	if abi >= 4 {
		// Handled with no rule allowing any port: no TCP at all.
		attr.Handled_access_net = netV4
	}
	if abi >= 6 {
		attr.Scoped = scopeV6
	}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		return fmt.Errorf("create ruleset: %w", e)
	}
	defer unix.Close(int(fd))
	handled := attr.Handled_access_fs
	rule := func(path string, rights uint64) error {
		p, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		defer unix.Close(p)
		pb := unix.LandlockPathBeneathAttr{Allowed_access: rights & handled, Parent_fd: int32(p)}
		if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&pb)), 0, 0, 0); e != 0 {
			return fmt.Errorf("rule for %s: %w", path, e)
		}
		return nil
	}
	// The job folder: everything but running programs from it.
	if err := rule(root, handled&^unix.LANDLOCK_ACCESS_FS_EXECUTE); err != nil {
		return err
	}
	for _, r := range read {
		// Landlock refuses folder rights on a file: a file gets reading
		// only.
		st, err := os.Stat(r)
		if err != nil {
			return err
		}
		rights := uint64(readRights)
		if !st.IsDir() {
			rights = unix.LANDLOCK_ACCESS_FS_READ_FILE
		}
		if err := rule(r, rights); err != nil {
			return err
		}
	}
	for _, l := range list {
		if err := rule(l, unix.LANDLOCK_ACCESS_FS_READ_DIR); err != nil {
			return err
		}
	}
	if err := rule(prog, (unix.LANDLOCK_ACCESS_FS_EXECUTE|unix.LANDLOCK_ACCESS_FS_READ_FILE)&fileRights); err != nil {
		return err
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); e != 0 {
		return fmt.Errorf("restrict: %w", e)
	}
	return nil
}

// bpf is one classic BPF instruction.
func bpf(code uint16, jt, jf uint8, k uint32) unix.SockFilter {
	return unix.SockFilter{Code: code, Jt: jt, Jf: jf, K: k}
}

// seccomp installs this thread's system call filter (jailFilter, per
// architecture). Allowed is the default: the list refuses what a
// compiler never needs and an attacker would.
func seccomp() error {
	prog, err := jailFilter()
	if err != nil {
		return err
	}
	fprog := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	if _, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&fprog))); e != 0 {
		return e
	}
	return nil
}

// filterFor builds the program: the wrong architecture is killed, the
// x32 numbers and the denied calls fail with EPERM, clone is allowed only
// for a thread, and clone3 (whose flags a filter cannot read) answers
// ENOSYS so the C library falls back to clone.
func filterFor(arch uint32, denied []uint32, sysClone, sysClone3 uint32) []unix.SockFilter {
	const (
		ld   = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jeq  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jge  = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		jset = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ret  = unix.BPF_RET | unix.BPF_K
	)
	eperm := uint32(unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM))
	p := []unix.SockFilter{
		bpf(ld, 0, 0, 4), // seccomp_data.arch
		bpf(jeq, 1, 0, arch),
		bpf(ret, 0, 0, unix.SECCOMP_RET_KILL_PROCESS),
		bpf(ld, 0, 0, 0), // seccomp_data.nr
		bpf(jge, 0, 1, 0x40000000),
		bpf(ret, 0, 0, eperm),
	}
	for _, nr := range denied {
		p = append(p, bpf(jeq, 0, 1, nr), bpf(ret, 0, 0, eperm))
	}
	p = append(p,
		bpf(jeq, 0, 1, sysClone3), bpf(ret, 0, 0, unix.SECCOMP_RET_ERRNO|uint32(unix.ENOSYS)),
		bpf(jeq, 0, 4, sysClone),
		bpf(ld, 0, 0, 16), // the low half of args[0], clone's flags
		bpf(jset, 1, 0, unix.CLONE_THREAD),
		bpf(ret, 0, 0, eperm),
		bpf(ret, 0, 0, unix.SECCOMP_RET_ALLOW),
		bpf(ret, 0, 0, unix.SECCOMP_RET_ALLOW),
	)
	return p
}
