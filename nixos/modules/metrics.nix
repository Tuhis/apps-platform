# What Prometheus needs from inside the VM. The disks are raw block devices to
# Kubernetes, so only the guest can tell how full they are; the rest is for
# sizing the VM, whose CPU and memory started as guesses.
{
  services.prometheus.exporters.node = {
    enable = true;
    port = 9100;
    openFirewall = true;
    extraFlags = [ "--collector.disable-defaults" ];
    enabledCollectors = [
      "cpu"
      "filesystem"
      "meminfo"
      "pressure"
    ];
  };
}
