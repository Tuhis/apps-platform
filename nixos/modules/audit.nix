# The kernel records which programs start, and which processes it kills for a
# forbidden system call. The worker reads it in the journal and tells the
# publisher what has no business here (internal/worker/alarm.go).
{ lib, ... }:
{
  security.audit = {
    enable = true;
    # A flood must not hold up programs that start. What the kernel drops instead is an
    # alarm of its own.
    backlogLimit = 8192;
    rules = [
      "--backlog_wait_time 0"
      # Only what is read: one line per program, and its arguments.
      "-a always,exclude -F msgtype=CWD"
      "-a always,exclude -F msgtype=PATH"
      "-a always,exclude -F msgtype=PROCTITLE"
      "-a always,exit -F arch=b64 -S execve,execveat -F success=1 -k apps-exec"
      "-a always,exit -F arch=b32 -S execve,execveat -F success=1 -k apps-exec"
    ];
  };
  # The journal listens in by itself. But without a daemon, the kernel would also
  # write every record to its own log. This one keeps nothing.
  security.auditd = {
    enable = true;
    settings = {
      write_logs = false;
      log_format = "RAW";
    };
    plugins = lib.genAttrs [ "af_unix" "remote" "filter" "syslog" ] (_: {
      active = false;
    });
  };
}
