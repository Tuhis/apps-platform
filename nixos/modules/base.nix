# The KubeVirt guest itself: boot, network, time, users, SSH, Nix.
{
  lib,
  pkgs,
  modulesPath,
  ...
}:
{
  # virtio drivers, GRUB on /dev/vda, a root that grows to fill its disk, and a
  # serial console.
  imports = [ "${modulesPath}/virtualisation/kubevirt.nix" ];
  # The profile turns it on, but the VM gets no cloud-init volume.
  services.cloud-init.enable = lib.mkForce false;

  networking.hostName = "apps";
  time.timeZone = "Europe/Helsinki";

  # Addresses come from KubeVirt's DHCP. Its DNS server does not: that is the
  # cluster's, which would let an app list internal names. Outside this VM, only
  # these two resolvers are reachable anyway.
  networking.useNetworkd = true;
  networking.nameservers = [
    "1.1.1.1"
    "9.9.9.9"
  ];
  networking.enableIPv6 = false;
  systemd.network.networks."99-ethernet-default-dhcp" = {
    dhcpV4Config = {
      UseDNS = false;
      UseDomains = false;
      UseNTP = false;
    };
    # The default matches every ethernet interface. Docker's belong to Docker.
    matchConfig.Name = "en* eth*";
  };
  services.resolved.settings.Resolve = {
    FallbackDNS = [ ];
    # Name discovery on the local network: two open ports nobody needs.
    LLMNR = "false";
    MulticastDNS = "false";
  };

  # The clock comes from the hypervisor. NTP would need a hole in the outbound
  # policy, which allows only web ports and DNS.
  boot.kernelModules = [ "ptp_kvm" ];
  services.timesyncd.enable = false;
  services.chrony = {
    enable = true;
    servers = [ ];
    extraConfig = ''
      refclock PHC /dev/ptp_kvm poll 3 dpoll -2 offset 0 stratum 2
      makestep 1 -1
    '';
  };
  systemd.services.chronyd = {
    # Not fatal: without the device the clock merely drifts.
    wants = [ "dev-ptp_kvm.device" ];
    after = [ "dev-ptp_kvm.device" ];
  };

  users.mutableUsers = false;
  users.users.tuhis = {
    isNormalUser = true;
    description = "Owner";
    extraGroups = [ "wheel" ];
    # The same public keys as https://github.com/Tuhis.keys.
    openssh.authorizedKeys.keys = import ../owner-keys.nix;
  };
  # There is no password to prompt for.
  security.sudo.wheelNeedsPassword = false;
  # Break-glass: only cluster admins can reach the serial console.
  services.getty.autologinUser = "root";
  services.openssh = {
    enable = true;
    settings = {
      PasswordAuthentication = false;
      KbdInteractiveAuthentication = false;
      PermitRootLogin = "no";
      # Never a way into the network the VM sits in.
      AllowTcpForwarding = false;
      AllowAgentForwarding = false;
    };
  };

  nix = {
    settings = {
      experimental-features = [
        "nix-command"
        "flakes"
      ];
      trusted-users = [ "@wheel" ];
      # comin runs as root. No service or app needs Nix.
      allowed-users = [
        "root"
        "@wheel"
      ];
      auto-optimise-store = true;
    };
    gc = {
      automatic = true;
      dates = "weekly";
      options = "--delete-older-than 14d";
    };
  };
  services.journald.extraConfig = "SystemMaxUse=1G";

  environment.systemPackages = with pkgs; [
    curl
    htop
    jq
  ];

  system.stateVersion = "26.05";
}
