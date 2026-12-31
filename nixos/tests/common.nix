# What worker.nix, limits.nix, network-limits.nix and secrets.nix share: the VM's
# real modules, a second machine that stands for the publisher and for visitors,
# and small apps.
#
# Most of those files are several tests, because CI runs them beside each other. A
# case belongs in the shortest one that has the apps it needs.
{ pkgs, lib }:
let
  # Throwaway certificates, made when the test is built.
  certs =
    pkgs.runCommand "test-certs"
      {
        nativeBuildInputs = [ pkgs.openssl ];
      }
      ''
        mkdir $out && cd $out
        ca() {
          openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 3650 \
            -subj "/CN=$1" -keyout $1.key -out $1.crt
        }
        cert() { # name, CA, usage
          openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$1" -keyout $1.key -out $1.csr
          printf "subjectAltName=DNS:$1\nextendedKeyUsage=$3" > ext
          openssl x509 -req -in $1.csr -CA $2.crt -CAkey $2.key -CAcreateserial -days 3650 -extfile ext -out $1.crt
        }
        ca ca
        cert apps-worker ca serverAuth
        cert apps-publisher ca clientAuth
        cert someone-else ca clientAuth
      '';

  # The client's other address, outside every range that the firewall treats as
  # private.
  internet = "203.0.113.10";

  # An app needs no registry: FROM scratch, with a static busybox in the upload.
  busybox = pkgs.pkgsStatic.busybox;
  source =
    {
      dockerfile ? ''
        FROM scratch
        COPY bin /bin
        COPY www /www
        RUN ["/bin/sh", "-c", "echo built > /www/built"]
        CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]
      '',
      index ? "v1",
      start ? "",
    }:
    pkgs.runCommand "source.tar.gz" { } ''
      mkdir -p bin www/cgi-bin
      cp ${busybox}/bin/busybox bin/
      for tool in sh httpd cat echo dd sleep nc env ls ln rm id kill head timeout touch; do ln -s busybox bin/$tool; done
      cp ${pkgs.writeText "Dockerfile" dockerfile} Dockerfile
      cp ${pkgs.writeText "index.html" index} www/index.html
      cp ${pkgs.writeScript "start" "#!/bin/sh\n${start}"} bin/start
      # Runs what it is sent, as an app that was taken over would.
      cp ${pkgs.writeScript "run" "#!/bin/sh\necho 'Content-Type: text/plain'\necho\nexec 2>&1\n. /dev/stdin\n"} www/cgi-bin/run
      cp ${pkgs.writeScript "headers" "#!/bin/sh\nprintf 'Content-Type: text/plain\r\nX-Long: %0'\"$QUERY_STRING\"'d\r\n\r\nok' 0\n"} www/cgi-bin/headers
      tar czf $out --owner=0 --group=0 .
    '';
  runs = start: ''
    FROM scratch
    COPY bin /bin
    COPY www /www
    CMD ["/bin/start"]
  '';

  # The Go tests' key, which is public, and values that are sealed for it.
  vectors = lib.importJSON ../../internal/worker/testdata/sealed-v1.json;

  # The app of the limits tests, which makes the load that it is told to.
  load = pkgs.buildGoModule {
    name = "load";
    src = ./load;
    vendorHash = null;
    env.CGO_ENABLED = 0;
  };
in
{
  inherit
    certs
    internet
    load
    source
    runs
    vectors
    ;

  # Stands for the share with the key, as a test has no virtiofs.
  testKeys = {
    systemd.services.test-keys = {
      wantedBy = [ "multi-user.target" ];
      before = [ "apps-worker.service" ];
      serviceConfig.Type = "oneshot";
      script = "install -D -m 0600 ${pkgs.writeText "key" vectors.private_key} /run/apps-secret-keys/current";
    };
  };

  loadApp = pkgs.runCommand "source.tar.gz" { } ''
    mkdir a && cp ${load}/bin/load a/
    printf 'FROM scratch\nCOPY load /load\nCMD ["/load"]\n' > a/Dockerfile
    tar czf $out --owner=0 --group=0 -C a .
  '';

  vm = {
    imports = [
      ../modules/base.nix
      ../modules/disks.nix
      ../modules/firewall.nix
      ../modules/network-limits.nix
      ../modules/containers.nix
      ../modules/metrics.nix
      ../modules/worker.nix
      ../modules/audit.nix
    ];
    apps.worker.settings = {
      CertFile = "${certs}/apps-worker.crt";
      KeyFile = "${certs}/apps-worker.key";
      CAFile = "${certs}/ca.crt";
      StartTimeout = "20s";
      LookEvery = "3s";
      BuildTimeout = "60s";
      BuildDisk = 512 * 1024 * 1024;
      BuildMemory = 1024 * 1024 * 1024;
      SystemMemory = 1024 * 1024 * 1024;
      # It would come from the internet. worker-toolchain has a stand-in.
      Toolchain = lib.mkDefault { };
      # So low that any runner's disk is faster.
      AppSpeed = {
        ReadBytes = 20 * 1024 * 1024;
        WriteBytes = 10 * 1024 * 1024;
        ReadOps = 1000;
        WriteOps = 200;
      };
    };
    networking.interfaces.eth1.ipv4.addresses = [
      {
        address = "203.0.113.1";
        prefixLength = 24;
      }
    ];
    # See isolation.nix for these three.
    boot.kernel.sysctl."vm.panic_on_oom" = lib.mkForce 0;
    systemd.services."serial-getty@ttyS0".enable = lib.mkForce false;
    virtualisation = {
      memorySize = 4096;
      cores = 4;
      emptyDiskImages = [
        {
          size = 16384;
          driveConfig.deviceExtraOpts.serial = "data";
        }
        {
          size = 4096;
          driveConfig.deviceExtraOpts.serial = "appdata";
        }
      ];
      fileSystems = {
        inherit ((import ../modules/disks.nix { inherit pkgs; }).fileSystems) "/data" "/appdata";
      };
    };
  };

  # Stands for the publisher, for the edge, for a private host and, on another
  # address, for the internet.
  client = {
    networking.firewall.enable = false;
    networking.interfaces.eth1.ipv4.addresses = [
      {
        address = internet;
        prefixLength = 24;
      }
    ];
    services.nginx = {
      enable = true;
      # Without a virtual host, nginx listens on nothing.
      virtualHosts.default.default = true;
    };
    environment.systemPackages = [ pkgs.curl ];
  };

  # Starts both, and gives the test script its words.
  prelude =
    nodes:
    let
      vmAddress = nodes.vm.networking.primaryIPAddress;
    in
    ''
      import contextlib, json, shlex, time, traceback

      ${(import ./docker-disk.nix { inherit pkgs lib; }).use}
      start_all()
      client.wait_for_open_port(80, timeout=120)
      vm.wait_for_unit("apps-worker.service", timeout=300)
      vm.wait_for_unit("apps-caddy.service", timeout=180)
      client.wait_until_succeeds("nc -z ${vmAddress} 8444", timeout=60)

      failures = []

      @contextlib.contextmanager
      def case(name):
          """One case that fails doesn't hide what the others find."""
          try:
              with subtest(name):
                  yield
          except Exception as e:
              traceback.print_exc()
              failures.append(f"{name}: {type(e).__name__} {e}"[:1000])

      def no_failures():
          for f in failures:
              print("FAILED", f)
          assert not failures

      def curl(cert="apps-publisher"):
          identity = f"--cert ${certs}/{cert}.crt --key ${certs}/{cert}.key" if cert else ""
          return f"curl -sS -m 90 --cacert ${certs}/ca.crt {identity} --connect-to apps-worker:8444:${vmAddress}:8444 https://apps-worker:8444/v1"

      def api(method, path, body="", expect=200):
          data = f"--data-binary {body}" if body else ""
          out = client.succeed(f"{curl()}{shlex.quote(path)} -X {method} {data} -w '\n%{{http_code}}'")
          text, status = out.rsplit("\n", 1)
          assert int(status) == expect, f"{method} {path}: {status} {text}"
          return json.loads(text)

      def wait(app, version, timeout=120):
          end = time.monotonic() + timeout
          while time.monotonic() < end:
              d = api("GET", f"/apps/{app}/deployments/{version}")
              if d["state"] in ("live", "failed"):
                  print(json.dumps(d, indent=1))
                  return d
              time.sleep(0.3)
          raise Exception(f"{app} {version} is still {d['state']}")

      def deploy(app, version, source, query="", state="live"):
          api("PUT", f"/apps/{app}/deployments/{version}{query}", f"@{source}", expect=202)
          d = wait(app, version)
          assert d["state"] == state, d
          return d

      def deploy_all(*deployments):
          """Of different apps. Builds take turns, but one app starts while the next is built."""
          for app, version, source, query in deployments:
              api("PUT", f"/apps/{app}/deployments/{version}{query}", f"@{source}", expect=202)
          for app, version, _, _ in deployments:
              d = wait(app, version)
              assert d["state"] == "live", d

      def get(app, path="/", extra=""):
          return client.succeed(f"curl -sS -m 10 {extra} -H 'Host: {app}.apps.tuhis.fi' http://${vmAddress}:8080{path}")

      def inside(app, script):
          return get(app, "/cgi-bin/run", f"--data-binary {shlex.quote(script)}")

      def serves(app, text):
          assert text in get(app), f"{app} doesn't serve {text}"
    '';
}
