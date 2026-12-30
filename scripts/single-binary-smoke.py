"""Exercise only the copied binary with a fresh home and a loopback model fixture."""
import argparse
import http.server
import json
from pathlib import Path
import subprocess
import threading
import urllib.request

from qa_environment import configure_model, isolated_instance
from smoke import Model


class Tools(Model):
    def do_POST(self):
        req = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        tools = {v['function']['name'] for v in req.get('tools', [])}
        msg = {'role': 'assistant', 'content': 'ok'}
        if 'process__exec' in tools and 'single-binary' in json.dumps(req['messages']):
            steps = [
                ('skill__open', {'id': 'sprout-operations'}, '运维排查'),
                ('skill__read', {'id': 'sprout-operations', 'path': 'references/config.md'}, 'Sprout 配置参考'),
                ('process__exec', {'command': 'pwd'}, 'exitCode'),
                ('file__read', {'path': 'workspace/sample.rtf'}, 'SingleBinaryDocument'),
            ]
            results = {m['tool_call_id']: m['content'] for m in req['messages'] if m['role'] == 'tool'}
            for name, args, expected in steps:
                if name in results:
                    value = results[name]
                    if expected not in value or (name == 'process__exec' and json.loads(value)['exitCode'] != 0):
                        self.server.error = (name, value[:300])
                        self.server.done.set()
                        break
                    continue
                if name not in tools:
                    domain = name.split('__')[0]
                    name, args = 'tool__load', {'paths': [domain]}
                    if 'load-' + domain in results:
                        self.server.error = results['load-' + domain][:300]
                        self.server.done.set()
                        break
                    call_id = 'load-' + domain
                else:
                    call_id = name
                msg = {'role': 'assistant', 'tool_calls': [{'id': call_id, 'type': 'function',
                       'function': {'name': name, 'arguments': json.dumps(args)}}]}
                break
            else:
                self.server.done.set()
        self.send_json({'choices': [{'finish_reason': 'tool_calls' if 'tool_calls' in msg else 'stop', 'message': msg}]})


def smoke(source):
    with isolated_instance(source) as (binary, env), http.server.ThreadingHTTPServer(('127.0.0.1', 0), Tools) as fixture:
        assert list(Path(binary).parent.iterdir()) == [Path(binary)]
        fixture.done, fixture.error = threading.Event(), None
        threading.Thread(target=fixture.serve_forever, daemon=True).start()
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

        def cli(command):
            return subprocess.check_output([binary, command], cwd='/', env=env, text=True, timeout=45).strip()

        def api(path, data=None, method=None):
            body = None if data is None else json.dumps(data).encode()
            request = urllib.request.Request(address + path, method=method, data=body, headers={'Content-Type': 'application/json'})
            with opener.open(request, timeout=10) as response:
                return json.load(response)

        home = Path(env['SPROUT_HOME'])
        config = home / 'config.yaml'
        try:
            address = cli('start')
            try:
                assert api('/healthz')['ready']
                api("/api/v1/sessions/primary", method="PUT")
                assert api('/api/v1/onboarding')['phase'] == 'not_started'
                assert config.stat().st_mode & 0o777 == 0o600
                cache = Path(env['SPROUT_CACHE_DIR']) / (home / 'instance-id').read_text().strip()
                assert not (cache / 'document-reader').exists()
                skills = api('/api/v1/skills')
                assert {'sprout-operations', 'sprout-app-building'} <= {s['id'] for s in skills}
                print(address, 'ready, onboarding, skills', len(skills))
            finally:
                cli('stop')
            original = config.read_bytes() + b'# preserve\n'
            config.write_bytes(original)
            configure_model(env, fixture.server_port, 'fixture')
            address = cli('start')
            try:
                assert config.read_bytes() == original
                assert api('/api/v1/permissions/exec')['available']
                workspace, = Path(env['SPROUT_WORKSPACE_DIR']).glob('*/workspace')
                (workspace / 'sample.rtf').write_bytes(rb'{\rtf1\ansi SingleBinaryDocument}')
                sid = api('/api/v1/sessions', {'kind': 'side_chat', 'title': '隔离验证'})['id']
                path = f'/api/v1/sessions/{sid}/messages'
                api(path, {'text': 'single-binary'})
                assert fixture.done.wait(15), str(api(path))[-700:]
                assert not fixture.error, fixture.error
                reader, = (cache / 'document-reader').glob('reader-*')
                assert reader.stat().st_mode & 0o777 == 0o700
                print('skill.open, skill.read, process.exec, file.read OK')
            finally:
                cli('stop')
        except Exception:
            if (home / 'daemon.log').exists():
                print((home / 'daemon.log').read_text()[-1200:])
            raise
        finally:
            fixture.shutdown()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    smoke(parser.parse_args().binary)
