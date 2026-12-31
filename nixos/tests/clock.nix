# NixOS's test driver gives its VMs a clock that leaves the VM each time somebody
# reads it. Docker, containerd and gVisor read it all the time: loading the
# builder's image took twice as long. This is the clock of the real VM.
{ lib, ... }:
{
  boot.kernelParams = lib.mkAfter [ "clocksource=kvm-clock" ];
}
