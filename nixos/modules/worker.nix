# The worker (cmd/worker), which builds and runs apps, and Caddy, which leads
# visitors to them. Both are ours; what they handle is not.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (import ../packages.nix { inherit pkgs; }) worker builderImage toolchain;
  cfg = config.apps.worker;
  inherit (config.virtualisation.docker.daemon.settings.runtimes) runsc;

  # Certificates for the publisher's connection, from outside the VM. They are
  # read for each connection, so renewing them needs nothing here. Without them
  # nobody can connect, and apps keep running.
  tls = "/run/apps-tls";

  # The private keys that open apps' secrets, in memory only. Without them, apps
  # that have secrets aren't started, and what runs stays up.
  secretKeys = "/run/apps-secret-keys";

  # Copies a virtiofs share into the VM's memory, and unmounts it again, because
  # KubeVirt stops its virtiofs server at the same moment as it asks the VM to
  # shut down, and unmounting would then hang.
  copyShare =
    {
      what,
      share,
      files,
      to,
    }:
    {
      description = "Copies ${what} into the VM";
      wantedBy = [ "multi-user.target" ];
      path = [
        pkgs.coreutils
        pkgs.util-linux
      ];
      script = ''
        mkdir -p ${to}-share
        if ! mount -t virtiofs -o ro ${share} ${to}-share; then
          echo "Not here: the VM has no share named ${share}." >&2
          exit 0
        fi
        # One rename, so the worker never sees a certificate beside the key of
        # another.
        new=$(mktemp -d ${to}.XXXXXX)
        trap 'rm -rf "$new"' EXIT # a copy that failed halfway
        cp -L ${to}-share/${files} "$new"
        umount ${to}-share
        ln -sfn "$new" ${to}.new
        old=$(readlink ${to} || true)
        mv -T ${to}.new ${to}
        trap - EXIT
        [ -z "$old" ] || rm -r "$old"
      '';
      serviceConfig = {
        Type = "oneshot";
        PrivateMounts = true;
        UMask = "0077";
      };
    };

  settings = {
    Listen = ":8444";
    CertFile = "${tls}/tls.crt";
    KeyFile = "${tls}/tls.key";
    CAFile = "${tls}/ca.crt";
    ClientName = "apps-publisher";
    SecretKeys = secretKeys;
    Metrics = ":9101";

    Domain = "apps.tuhis.fi";
    AppData = "/appdata";
    Scratch = "/data/worker";
    DockerSocket = "/run/docker.sock";
    CaddySocket = "/run/apps-caddy/admin.sock";
    CaddyConfig = "/var/lib/apps-caddy/config.json";
    CaddyBusyLog = "/run/apps-caddy/busy.log";
    OutputCounts = "/run/apps-output";
    ResolvConf = "/etc/apps/resolv.conf";
    Runtime = "runsc";
    Cgroups = "/sys/fs/cgroup";
    RuntimeVersion = runsc.path;
    BuilderImage = "apps-builder:${builderImage.imageTag}";
    Toolchain = {
      inherit (toolchain) name;
      source = "${toolchain.source}";
      refresh = "168h"; # for updates of the image that has this name
    };

    FirstPort = 20001;
    LastPort = 20200;

    StartTimeout = "30s";
    LookEvery = "15s";
    SettleEvery = "1m";
    BuildTimeout = "10m";
    TrashFor = "336h"; # 14 days
    KeepVersions = 3;
    MaxUpload = 50 * mib;
    MaxImage = 1536 * mib;
    BuildDisk = 8192 * mib;
    BuildMemory = 4096 * mib;
    BuildCPUs = 4;
    # The VM's memory less this and BuildMemory is for apps. Caddy may use 1536 MB
    # of it.
    SystemMemory = 2560 * mib;
    Promise = 128 * mib;
    MaxLog = 64 * 1024;
    MaxSecret = 32 * 1024;
    MaxRequests = 100;
    DefaultLimits = {
      memory_mb = 512;
      milli_cpu = 1000;
      data_mb = 1024;
    };
    MaxLimits = {
      memory_mb = 2048;
      milli_cpu = 4000;
      data_mb = 10240;
    };
    # For all apps of one person together.
    DefaultOwner = {
      memory_mb = 2048;
      disk_mb = 30720;
    };
    MaxOwner = {
      memory_mb = 8192;
      disk_mb = 61440;
    };
    AppImages = 3072 * mib;
    # In a second, on each of the two disks. Cautious, until the metrics say what
    # apps need and the disks can do.
    AppSpeed = {
      ReadBytes = 100 * mib;
      WriteBytes = 40 * mib;
      ReadOps = 1000;
      WriteOps = 300;
    };
    BuildSpeed = {
      ReadBytes = 200 * mib;
      WriteBytes = 100 * mib;
      ReadOps = 2000;
      WriteOps = 1000;
    };
  }
  // cfg.settings;
  mib = 1024 * 1024;
in
{
  options.apps.worker.settings = lib.mkOption {
    type = lib.types.attrsOf lib.types.anything;
    default = { };
    description = "Overrides, for the tests.";
  };

  config = {
    environment.etc."apps/worker.json".text = builtins.toJSON settings;
    # Whether what is sealed for a public key opens here.
    environment.systemPackages = [
      (pkgs.writeShellScriptBin "apps-check-key" ''
        exec ${lib.getExe worker} -keys ${secretKeys} check-key "$@"
      '')
    ];

    # If Docker's first start fails, systemd drops the worker's, and later starts
    # only Docker again.
    systemd.services.docker.postStart = "${config.systemd.package}/bin/systemctl --no-block start apps-worker.service";

    systemd.services.apps-worker = {
      description = "Builds and runs friends' apps";
      wantedBy = [ "multi-user.target" ];
      requires = [ "docker.service" ];
      after = [
        "docker.service"
        "apps-caddy.service"
        "apps-tls.service"
        "apps-secret-keys.service"
        "network-online.target"
      ];
      wants = [
        "apps-caddy.service"
        "network-online.target"
      ];
      # Never without the disk: it would start afresh on the root disk.
      unitConfig.RequiresMountsFor = [
        "/data"
        "/appdata"
      ];
      restartTriggers = [ config.environment.etc."apps/worker.json".source ];
      path = [
        config.virtualisation.docker.package
        pkgs.coreutils
        pkgs.nftables
        pkgs.xfsprogs
        config.systemd.package # systemctl, for the slices
      ];
      preStart = ''
        install -d -m 0700 /data/worker
        # Loading takes most of a minute on a slow disk, and the tag is a hash.
        docker image inspect ${settings.BuilderImage} >/dev/null 2>&1 || docker load -q < ${builderImage}
      '';
      serviceConfig = {
        ExecStart = "${lib.getExe worker} -config /etc/apps/worker.json";
        Restart = "always";
        RestartSec = 2;
        # Root, because it needs Docker's socket, which is the same as root.
        # This keeps its mistakes away from the rest of the system.
        ProtectSystem = "strict";
        ReadWritePaths = [
          "/appdata"
          "/data"
          "/var/lib/apps-caddy"
        ];
        ProtectHome = true;
        PrivateTmp = true;
        NoNewPrivileges = true;
        ProtectKernelModules = true;
        ProtectKernelTunables = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
          "AF_NETLINK" # nft, to read what was refused to each app
        ];
      };
    };

    users.users.apps-caddy = {
      isSystemUser = true;
      group = "apps-caddy";
    };
    users.groups.apps-caddy = { };
    # Root's directory: Caddy only reads what the worker writes there.
    systemd.tmpfiles.rules = [ "d /var/lib/apps-caddy 0755 root root" ];
    systemd.services.apps-caddy = {
      description = "Leads visitors to friends' apps";
      wantedBy = [ "multi-user.target" ];
      after = [ "network.target" ];
      environment = {
        XDG_DATA_HOME = "/tmp";
        XDG_CONFIG_HOME = "/tmp";
      };
      serviceConfig = {
        # The worker's last config, so that a restart of Caddy alone brings the
        # apps back. The very first time there is none yet.
        ExecStart = pkgs.writeShellScript "apps-caddy" ''
          config=/var/lib/apps-caddy/config.json
          [ -s "$config" ] || config=${
            pkgs.writeText "empty.json" (builtins.toJSON { admin.listen = "unix//run/apps-caddy/admin.sock"; })
          }
          exec ${lib.getExe pkgs.caddy} run --config "$config"
        '';
        Restart = "always";
        RestartSec = 2;
        User = "apps-caddy";
        Group = "apps-caddy";
        RuntimeDirectory = "apps-caddy";
        # Measured in network-limits.nix, with five apps at their limit of requests
        # and of headers. Caddy sets GOMEMLIMIT to 90 % of it.
        MemoryMax = "1536M";
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        NoNewPrivileges = true;
        CapabilityBoundingSet = "";
        ProtectKernelModules = true;
        ProtectKernelTunables = true;
        ProtectControlGroups = true;
      };
    };

    # Both come as a virtiofs share.
    systemd.services.apps-tls = copyShare {
      what = "the worker's certificates";
      share = "worker-tls";
      files = "{tls.crt,tls.key,ca.crt}";
      to = tls;
    };
    systemd.services.apps-secret-keys = copyShare {
      what = "the keys that open apps' secrets";
      share = "apps-secret-keys";
      files = "*"; # one or two, whatever they are called
      to = secretKeys;
    };
    # Certificates are renewed long before they expire, and a new key is there
    # long before it is used.
    systemd.timers = lib.genAttrs [ "apps-tls" "apps-secret-keys" ] (_: {
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnCalendar = "hourly";
        RandomizedDelaySec = "5m";
      };
    });

    # Who may connect from outside is the network policy's decision.
    networking.firewall.allowedTCPPorts = [
      8080
      8444
      9101
    ];
  };
}
