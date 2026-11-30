//! The engine confines itself before it reads a job or a picture.
//!
//! Outside limits (set by internal/imageops on the process: address space,
//! file size, time) bound what a hostile picture can cost; these inside
//! ones bound what it can do if a decoder bug let it run code:
//!
//! - no_new_privs: nothing it starts can gain privileges.
//! - Landlock: files may be read and written only inside the job's folder;
//!   no TCP connection or listening socket (ABI 4 and later); no signals
//!   to or abstract sockets of other processes (ABI 6 and later). The
//!   kernel's support decides how much holds; the report says which.
//! - seccomp: the system calls for networking (every socket), starting
//!   programs, tracing other processes and changing the system fail with
//!   EPERM, whatever Landlock managed.

use std::collections::BTreeMap;
use std::fmt;
use std::path::Path;

use anyhow::{Context, Result};
use landlock::{ABI, Access, AccessFs, AccessNet, Ruleset, RulesetAttr, RulesetCreatedAttr, RulesetStatus, Scope, path_beneath_rules};
use seccompiler::{BpfProgram, SeccompAction, SeccompFilter, TargetArch};

/// What held, for the report.
#[derive(Clone, Copy)]
pub struct State {
    landlock: &'static str,
}

impl fmt::Display for State {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "seccomp+{}", self.landlock)
    }
}

/// enter confines the process to root.
pub fn enter(root: &Path) -> Result<State> {
    // SAFETY: prctl with these arguments has no memory effects.
    if unsafe { libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) } != 0 {
        return Err(std::io::Error::last_os_error()).context("no_new_privs");
    }
    let abi = ABI::V6;
    let status = Ruleset::default()
        .handle_access(AccessFs::from_all(abi))?
        .handle_access(AccessNet::from_all(abi))?
        .scope(Scope::from_all(abi))?
        .create()?
        .add_rules(path_beneath_rules([root], AccessFs::from_all(abi)))?
        .restrict_self()
        .context("landlock")?;
    seccomp().context("seccomp")?;
    let landlock = match status.ruleset {
        RulesetStatus::FullyEnforced => "landlock",
        RulesetStatus::PartiallyEnforced => "landlock-partial",
        _ => "no-landlock",
    };
    Ok(State { landlock })
}

/// The system calls refused outright.
const DENIED: &[i64] = &[
    libc::SYS_socket,
    libc::SYS_socketpair,
    libc::SYS_connect,
    libc::SYS_bind,
    libc::SYS_listen,
    libc::SYS_accept,
    libc::SYS_accept4,
    libc::SYS_sendto,
    libc::SYS_sendmsg,
    libc::SYS_recvfrom,
    libc::SYS_recvmsg,
    libc::SYS_execve,
    libc::SYS_execveat,
    libc::SYS_fork,
    libc::SYS_vfork,
    libc::SYS_ptrace,
    libc::SYS_process_vm_readv,
    libc::SYS_process_vm_writev,
    libc::SYS_mount,
    libc::SYS_umount2,
    libc::SYS_unshare,
    libc::SYS_setns,
    libc::SYS_chroot,
    libc::SYS_pivot_root,
    libc::SYS_kexec_load,
    libc::SYS_init_module,
    libc::SYS_finit_module,
    libc::SYS_bpf,
    libc::SYS_perf_event_open,
    libc::SYS_userfaultfd,
    libc::SYS_keyctl,
    libc::SYS_add_key,
    libc::SYS_request_key,
    libc::SYS_io_uring_setup,
];

fn seccomp() -> Result<()> {
    let rules: BTreeMap<i64, Vec<seccompiler::SeccompRule>> = DENIED.iter().map(|n| (*n, vec![])).collect();
    let arch: TargetArch = std::env::consts::ARCH.try_into().context("architecture")?;
    let filter = SeccompFilter::new(rules, SeccompAction::Allow, SeccompAction::Errno(libc::EPERM as u32), arch)?;
    let prog: BpfProgram = filter.try_into()?;
    seccompiler::apply_filter(&prog)?;
    Ok(())
}
