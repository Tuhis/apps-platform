# The real publisher and the real worker together: secrets that creators type, on
# their way to an app, through the loss of the VM's disks, and to another key
# (docs/12-durable-secrets.md, SK4 and SK5). The client runs the publisher with its
# database, and stands for the proxy in front of it: it sets the login's headers.
#
# Two tests, because CI runs them beside each other, and a change to the publisher
# waits for nothing else of the VM.
{ pkgs, lib }:
let
  inherit (import ./common.nix { inherit pkgs lib; })
    certs
    prelude
    vm
    client
    source
    runs
    vectors
    testKeys
    ;
  inherit (import ../packages.nix { inherit pkgs; }) publisher worker;

  plain = source { };
  # It must not name the value, as the source is kept too.
  needy = source {
    dockerfile = runs "";
    start = "[ -n \"$API_KEY\" ] || { echo no key, no app; exit 1; }; exec httpd -f -p 8080 -h /www";
  };

  fgaKey = "test-key";

  test = script: {
    nodes = {
      vm = {
        imports = [
          vm
          testKeys
        ];
        # On a host without /dev/ptp_kvm, as inside another VM, it waits five minutes
        # for that, and the worker for it. The VM boots twice here.
        systemd.services.chronyd.wantedBy = lib.mkForce [ ];
        # As in production: the other tests' short ones are for what runs into them.
        apps.worker.settings = {
          BuildTimeout = lib.mkForce "10m";
          StartTimeout = lib.mkForce "30s";
        };
      };
      client =
        { nodes, ... }:
        {
          imports = [ client ];
          virtualisation.memorySize = 2048;
          # The name in the worker's certificate.
          networking.hosts.${nodes.vm.networking.primaryIPAddress} = [ "apps-worker" ];
          environment.systemPackages = [ publisher ];
          services.nginx.virtualHosts.default.locations."/ntfy".return = "200";
          services.postgresql = {
            enable = true;
            package = pkgs.postgresql_18;
            # Nothing here has to outlive a crash, and a slow disk would take minutes.
            initdbArgs = [ "--no-sync" ];
            settings.fsync = false;
            ensureDatabases = [ "publisher" ];
            ensureUsers = [
              {
                name = "publisher";
                ensureDBOwnership = true;
              }
            ];
          };
          # The publisher asks it about every request, and refuses without it.
          systemd.services.openfga = {
            wantedBy = [ "multi-user.target" ];
            serviceConfig = {
              ExecStart = "${lib.getExe pkgs.openfga} run --playground-enabled=false --authn-method=preshared --authn-preshared-keys=${fgaKey} --log-level=warn";
              DynamicUser = true;
            };
          };
          users.users.publisher = {
            isSystemUser = true;
            group = "publisher";
          };
          users.groups.publisher = { };
          systemd.services.publisher = {
            wantedBy = [ "multi-user.target" ];
            wants = [ "postgresql.target" ];
            after = [
              "postgresql.target"
              "openfga.service"
            ];
            environment = {
              NAME = "test";
              PUBLIC_URL = "http://127.0.0.1:8000";
              LISTEN = "127.0.0.1:8000";
              METRICS_LISTEN = "127.0.0.1:9090";
              ISSUER = "http://127.0.0.1/login";
              SCOPE = "apps";
              APPS_DOMAIN = "apps.tuhis.fi";
              DATA_DIR = "/var/lib/publisher";
              DATABASE_URL = "postgres:///publisher?host=/run/postgresql";
              NTFY_URL = "http://127.0.0.1/ntfy";
              NTFY_TOKEN_FILE = pkgs.writeText "token" "test-token";
              OPENFGA_URL = "http://127.0.0.1:8080";
              OPENFGA_KEY_FILE = pkgs.writeText "key" fgaKey;
              WORKER_URL = "https://apps-worker:8444";
              WORKER_CERT = "${certs}/apps-publisher.crt";
              WORKER_KEY = "${certs}/apps-publisher.key";
              WORKER_CA = "${certs}/ca.crt";
            };
            serviceConfig = {
              ExecStart = lib.getExe publisher;
              # The test puts SECRETS_PUBLIC_KEY there.
              EnvironmentFile = "-/run/publisher.env";
              User = "publisher";
              StateDirectory = "publisher";
              Restart = "on-failure";
              RestartSec = 2;
            };
          };
        };
    };

    testScript =
      { nodes, ... }:
      let
        vm = nodes.vm.networking.primaryIPAddress;
      in
      ''
        import base64, html, re

        def worker_is_up():
            # wait_for_unit gives up between two starts of Docker, if the first failed.
            # Loading the builder's image alone takes minutes on a busy machine.
            vm.wait_until_succeeds("systemctl is-active apps-worker", timeout=900)

        ${(import ./docker-disk.nix { inherit pkgs lib; }).use}
        start_all()
        worker_is_up()
        ${prelude nodes}
        PUBLISHER = "http://127.0.0.1:8000"
        # As the proxy sets them.
        ALICE = "-H 'X-Apps-User-Id: 0a1b2c3d-0000-4000-8000-000000000001' -H 'X-Apps-User: alice'"

        def tool(name, /, refused=False, **args):
            """What an agent gets from a tool, over MCP."""
            call = {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": name, "arguments": args}}
            out = client.succeed(
                f"curl -sS --fail-with-body -m 90 {ALICE} -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream'"
                f" --data-binary {shlex.quote(json.dumps(call))} {PUBLISHER}/mcp")
            result = json.loads(out)["result"]
            text = result["content"][0]["text"]
            assert result.get("isError", False) == refused, text
            return text

        def publish(app, source):
            """Uploads a source with the command that the agent is given, and deploys it."""
            offer = tool("prepare_upload", app=app)
            command = next(line for line in offer.splitlines() if line.startswith("tar "))
            upload = offer.split("call deploy with upload_id ")[1][:32]
            client.succeed(f"rm -rf /tmp/source && mkdir /tmp/source && cd /tmp/source && tar xzf {source} && {command}")
            text = tool("deploy", app=app, upload_id=upload)
            for _ in range(12):
                waits = re.match(r"Version (\d+) of \S+ (is still running|waits)", text)
                if not waits:
                    break
                text = tool("get_deployment", app=app, version=int(waits[1]))
            print(text)
            return text

        def type_secret(app, name, value):
            """Opens the link from request_secret, types the value, and returns what the page after it says."""
            link = re.search(r"open (\S+) and", tool("request_secret", app=app, name=name))
            assert link
            client.succeed(f"curl -sS --fail-with-body -m 10 {ALICE} {link[1]} | grep 'name=\"value\"'")
            out = client.succeed(
                f"curl -sS -m 150 {ALICE} -H 'Origin: {PUBLISHER}' -H 'Sec-Fetch-Site: same-origin' --data-urlencode {shlex.quote('value=' + value)}"
                f" -o /tmp/page -w '%{{http_code}} %{{redirect_url}}' {link[1]}")
            assert out == f"303 {link[1]}/saved", out + client.succeed("cat /tmp/page")
            page = client.succeed(f"curl -sS --fail-with-body -m 10 {ALICE} {link[1]}/saved")
            says = re.search('<section class="say">(.*?)</section>', page, re.S)
            assert says, page
            return " ".join(html.unescape(re.sub("<[^>]*>", " ", says[1])).split())

        def admin(command):
            return client.succeed(f"publisher admin {command}")

        def container(app):
            return vm.succeed("docker inspect -f '{{.Id}} {{.State.StartedAt}} {{.RestartCount}}' app-" + app).strip()

        def has(app, value):
            return inside(app, "echo \"<$API_KEY>\"").strip() == f"<{value}>"

        def patterns(value):
            """For grep: a value as it is, in base64, and in hex, as a dump or the audit log has bytes.
            Backwards on the command line, as the VM's journal has the arguments of every program."""
            raw = value if isinstance(value, bytes) else value.encode()
            whole = raw[: len(raw) // 3 * 3]  # the rest depends on what follows
            forms = [base64.b64encode(whole).decode(), raw.hex(), raw.hex().upper()] + ([value] if isinstance(value, str) else [])
            return "-f <(printf '%s\\n' " + " ".join(shlex.quote(f[::-1]) for f in forms) + " | rev)"

        DUMP = "runuser -u postgres -- pg_dump publisher"

        def holds(machine, command, value):
            machine.succeed(f"{command} > /tmp/searched")
            return int(machine.succeed(f"grep -acF {patterns(value)} /tmp/searched || test $? = 1")) > 0

        def nowhere(*values):
            """None of them is in the database, the publisher's files or a journal, where something else is found."""
            for machine, command, there in [
                (client, DUMP, "legacy"),
                (client, "tar cf - /var/lib/publisher", "legacy"),
                (client, "journalctl -a -o export", '"msg":"serving"'),
                (vm, "journalctl -a -o export", "app=legacy"),
            ]:
                assert holds(machine, command, there), f"{machine.name}: {command} doesn't have {there}"
                for value in values:
                    assert not holds(machine, command, value), f"{machine.name}: {command} has {value}"

        def files(value):
            """The VM's files that have a value. Docker keeps a container's environment (OD4), so its own count as one."""
            found = vm.succeed(f"grep -rlaF {patterns(value)} /appdata /data /etc /run /var 2>/dev/null || true").split()
            there = {"docker" if re.match("/(data|run|var/lib)/(docker|containerd)/", f) else f for f in found}
            print(f"{there or 'no file'} has it")
            return there

        def saved():
            """How many secrets the database has of each app."""
            rows = client.succeed("runuser -u postgres -- psql -d publisher -Atc 'SELECT app, count(*) FROM secrets GROUP BY app'")
            return dict(row.split("|") for row in rows.split())

        with subtest("the publisher knows its user, once the operator has given them a role"):
            client.wait_for_unit("publisher.service", timeout=120)
            client.wait_until_succeeds("publisher admin access-init", timeout=60)
            client.wait_until_succeeds("curl -sf http://127.0.0.1:9090/ready", timeout=60)
            client.fail(f"curl -sSf -m 10 {ALICE} {PUBLISHER}/")
            admin("role alice creator")
            client.succeed(f"curl -sSf -m 10 {ALICE} {PUBLISHER}/")

        ${script vm}
      '';
  };
in
{
  # How a secret gets to an app, and how the key is replaced.
  secrets-keys = test (vm: ''
    with subtest("without the public key, only the VM has a secret, in plaintext"):
        tool("create_app", name="legacy")
        assert "deploy legacy once first" in tool("request_secret", refused=True, app="legacy", name="API_KEY")
        assert "Version 1 of legacy was deployed" in publish("legacy", "${plain}")
        assert "legacy is running with it." in type_secret("legacy", "API_KEY", "typed-as-plaintext")
        assert has("legacy", "typed-as-plaintext")
        assert files("typed-as-plaintext") == {"docker", "/appdata/apps/legacy/secrets.json"}
        assert saved() == {}

    with subtest("secrets-adopt takes it over, and the app isn't restarted"):
        before = container("legacy")
        client.succeed("echo 'SECRETS_PUBLIC_KEY=${vectors.public_key}' > /run/publisher.env", "systemctl restart publisher")
        # Once it has compared the two, it still leaves this to the operator.
        client.wait_until_succeeds("curl -s http://127.0.0.1:9090/metrics | grep 'apps_publisher_secrets_differing 0'", timeout=60)
        assert saved() == {}
        vm.succeed("test -e /appdata/apps/legacy/secrets.json")
        assert admin("secrets-adopt") == "legacy: took 1 secrets from the app server\ndone\n"
        assert container("legacy") == before
        assert saved() == {"legacy": "1"}
        vm.succeed("test -e /appdata/apps/legacy/sealed.json", "test ! -e /appdata/apps/legacy/secrets.json")
        assert files("typed-as-plaintext") == {"docker"}
        nowhere("typed-as-plaintext")
        assert has("legacy", "typed-as-plaintext")
        assert admin("secrets-adopt") == "legacy: nothing to do: the same secrets here and there\ndone\n"

    with subtest("a secret set before the first deploy is there at the first attempt"):
        tool("create_app", name="needy")
        assert "It gets the value when it starts." in type_secret("needy", "API_KEY", "typed-before-deploy")
        assert [a["name"] for a in api("GET", "/apps")["apps"]] == ["legacy"]
        assert "Version 1 of needy was deployed" in publish("needy", "${needy}")
        assert has("needy", "typed-before-deploy")

    with subtest("a secret set while the worker is away arrives by itself"):
        first = container("needy")
        vm.succeed("systemctl stop apps-worker")
        assert "it gets it by itself." in type_secret("needy", "API_KEY", "typed-while-away")
        assert has("needy", "typed-before-deploy") and container("needy") == first
        vm.succeed("systemctl start apps-worker")
        client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
        # The publisher looks twice a minute. Meanwhile the control for this app: the
        # same one without a secret.
        tool("create_app", name="hasty")
        text = publish("hasty", "${needy}")
        assert "Version 1 of hasty failed" in text and "no key, no app" in text, text
        tool("delete_app", app="hasty")
        client.wait_until_succeeds(
            "curl -s -m 10 -H 'Host: needy.apps.tuhis.fi' --data-binary 'echo $API_KEY' http://${vm}:8080/cgi-bin/run | grep typed-while-away", timeout=120)
        assert has("needy", "typed-while-away")
        assert container("legacy") == before
        assert files("typed-while-away") == {"docker"}
        nowhere("typed-as-plaintext", "typed-before-deploy", "typed-while-away")

    with subtest("the key is replaced while the apps run, and nobody notices"):
        old = "${vectors.key_id}"

        def sealed_for():
            """The keys that sealed values are for: in the database, and in the VM."""
            there = [json.loads(vm.succeed(f"cat {f}"))["secrets"] for f in vm.succeed("ls /appdata/apps/*/sealed.json").split()]
            return set(sql("SELECT DISTINCT key FROM secrets").split()), {s["key"] for secrets in there for s in secrets.values()}

        def sql(query):
            return client.succeed(f"runuser -u postgres -- psql -d publisher -v ON_ERROR_STOP=1 -Atqc {shlex.quote(query)}").strip()

        tool("create_app", name="early")
        assert "It gets the value when it starts." in type_secret("early", "API_KEY", "typed-for-the-old-key")
        running = {app: container(app) for app in ["legacy", "needy"]}
        assert sealed_for() == ({old}, {old})

        # The worker reads its keys each time. The pair is made here, and is in no other place.
        vm.succeed("${lib.getExe worker} new-key 2>/tmp/public | (umask 077; cat > /run/apps-secret-keys/next)")
        public = vm.succeed("sed -n 's/^public key: //p' /tmp/public").strip()
        new = vm.succeed("sed -n 's/^key ID: //p' /tmp/public").strip()
        vm.succeed(f"apps-check-key {public}", "apps-check-key ${vectors.public_key}")
        assert sorted(api("GET", "/apps")["secret_keys"]) == sorted([old, new])
        client.succeed(f"echo 'SECRETS_PUBLIC_KEY={public}' > /run/publisher.env", "systemctl restart publisher")
        client.wait_until_succeeds("curl -s http://127.0.0.1:9090/metrics | grep 'apps_publisher_secrets_differing 0'", timeout=60)
        client.fail(f"publisher admin secrets-retire {old}")

        # Cut short between the worker's part and the database's.
        sql("CREATE FUNCTION cut() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'cut short'; END $$")
        sql("CREATE TRIGGER cut BEFORE INSERT ON secrets FOR EACH ROW WHEN (NEW.app = 'needy') EXECUTE FUNCTION cut()")
        out = admin("secrets-rekey")
        assert "legacy: 1 secrets are sealed for the new key now\n" in out and "needy: nothing done: " in out, out
        assert f"the key {old} can't be retired yet:\n  needy: " in out, out
        why = client.fail(f"publisher admin secrets-retire {old} 2>&1")
        assert "nothing was deleted" in why and "needy: " in why and "legacy: " not in why, why
        sql("DROP TRIGGER cut ON secrets")

        out = admin("secrets-rekey")
        assert "legacy: nothing to do: " in out and "needy: 1 secrets are sealed for the new key now\n" in out, out
        assert f"nothing needs the key {old} any more" in out, out
        assert sealed_for() == ({old, new}, {new})
        assert saved() == {"early": "2", "legacy": "2", "needy": "2"}

        assert admin(f"secrets-retire {old}").startswith("deleted 3 sealed values.")
        assert sealed_for() == ({new}, {new})
        assert saved() == {"early": "1", "legacy": "1", "needy": "1"}
        assert {app: container(app) for app in running} == running

        # Without the old key, after a restart of the worker, everything opens.
        vm.succeed("rm /run/apps-secret-keys/current", "systemctl restart apps-worker")
        client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
        there = api("GET", "/apps")
        assert there["secret_keys"] == [new], there
        assert not [a for a in there["apps"] if a.get("secrets_error")], there
        assert {app: container(app) for app in running} == running
        # Each start opens them again.
        for app, typed in [("legacy", "typed-as-plaintext"), ("needy", "typed-while-away")]:
            api("POST", f"/apps/{app}/stop")
            api("POST", f"/apps/{app}/start")
            assert container(app) != running[app] and has(app, typed)
        assert "Version 1 of early was deployed" in publish("early", "${needy}")
        assert has("early", "typed-for-the-old-key")
        assert "needy is running with it." in type_secret("needy", "API_KEY", "typed-for-the-new-key")
        assert has("needy", "typed-for-the-new-key") and sealed_for() == ({new}, {new})
        nowhere("typed-as-plaintext", "typed-while-away", "typed-for-the-old-key", "typed-for-the-new-key")
        tool("delete_app", app="early")

    with subtest("a deleted app's secrets are neither in the VM nor in the database"):
        def sealed():
            return vm.succeed("find /appdata -name '*sealed.json' -o -name '*secrets.json' -o -name '.tmp-*'").split()
        value = base64.b64decode(json.loads(vm.succeed("cat /appdata/apps/needy/sealed.json"))["secrets"]["API_KEY"]["sealed"])
        assert saved() == {"legacy": "1", "needy": "1"}
        assert holds(client, DUMP, value)
        assert files(value) == {"/appdata/apps/needy/sealed.json"}
        assert sorted(sealed()) == ["/appdata/apps/legacy/sealed.json", "/appdata/apps/needy/sealed.json"]
        tool("delete_app", app="needy")
        assert saved() == {"legacy": "1"}
        assert not holds(client, DUMP, value)
        assert files(value) == set() and files("typed-while-away") == set()
        assert sealed() == ["/appdata/apps/legacy/sealed.json"]
        vm.succeed("ls -d /appdata/trash/needy-*/data")
        assert has("legacy", "typed-as-plaintext")
        nowhere("typed-as-plaintext", "typed-before-deploy", "typed-while-away")
  '');

  # The VM's disks are lost.
  secrets-loss = test (vm: ''
    with subtest("one app's secret was adopted, and another's typed before its first deploy"):
        tool("create_app", name="legacy")
        assert "Version 1 of legacy was deployed" in publish("legacy", "${plain}")
        assert "legacy is running with it." in type_secret("legacy", "API_KEY", "typed-as-plaintext")
        client.succeed("echo 'SECRETS_PUBLIC_KEY=${vectors.public_key}' > /run/publisher.env", "systemctl restart publisher")
        client.wait_until_succeeds("curl -s http://127.0.0.1:9090/metrics | grep 'apps_publisher_secrets_differing 0'", timeout=60)
        assert admin("secrets-adopt") == "legacy: took 1 secrets from the app server\ndone\n"
        tool("create_app", name="needy")
        assert "It gets the value when it starts." in type_secret("needy", "API_KEY", "typed-before-deploy")
        assert "Version 1 of needy was deployed" in publish("needy", "${needy}")
        assert saved() == {"legacy": "1", "needy": "1"}

    with subtest("after the loss of the VM's disks, one rebuild-all brings back every app"):
        vm.shutdown()
        lost = sorted(vm.state_dir.glob("*.qcow2"))
        assert len(lost) == 3, lost  # root, data and appdata
        for disk in lost:
            disk.unlink()
        vm.start()
        worker_is_up()
        client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
        there = api("GET", "/apps")
        assert there["apps"] == [] and there["secret_keys"] == ["${vectors.key_id}"], there
        vm.fail("ls -d /appdata/apps/*")
        assert vm.succeed("docker ps -aq") == ""
        for app in ["legacy", "needy"]:
            assert "no app here" in get(app)
            client.wait_until_succeeds(f"publisher admin list | grep '^{app} .*not on the app server'", timeout=60)

        out = admin("rebuild-all")
        assert out == "legacy: live again, as version 2\nneedy: live again, as version 2\ndone\n", out
        serves("legacy", "v1")
        serves("needy", "v1")
        assert has("legacy", "typed-as-plaintext") and has("needy", "typed-before-deploy")
        assert files("typed-as-plaintext") == files("typed-before-deploy") == {"docker"}
  '');
}
