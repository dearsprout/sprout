#!/usr/bin/env python3
"""Enforce source dependency direction without loading build evidence packages."""
from pathlib import Path
import re
import sys
import subprocess

root = Path(__file__).resolve().parents[1]
prefix = 'github.com/dearsprout/sprout/internal/'
errors = []

# Production dependencies. Test fixtures may use the real store from external test packages.
allowed = {
    "shared": {"shared"},
    "runtime": {"shared", "runtime"},
    "security": {"shared", "runtime", "security"},
    "registry": {"shared", "runtime", "capabilities", "registry"},
    "capabilities": {"shared", "runtime", "capabilities"},
    "features": {"shared", "runtime", "security", "capabilities", "features"},
    "adapters": {"shared", "runtime", "security", "capabilities", "features", "adapters"},
    "transport": {"shared", "features", "transport"},
    "bootstrap": {"shared","runtime","security","registry","capabilities","features","adapters","transport","config","bootstrap"},
    "config": {"config", "shared", "runtime", "security"},
}
kernel = {
    "llm": set(), "job": set(), "prompt": set(), "hook": set(),
    "tool": {"llm", "job", "hook"},
    "agent": {"llm", "job", "prompt", "tool", "hook"},
    "builtin": {"agent", "llm", "job", "prompt", "tool", "hook"},
    "dispatch": {"agent"},
    "external": {"agent", "llm", "job", "prompt", "tool", "hook"},
    "subagent": {"agent", "job", "tool", "llm", "hook"},
}
product = re.compile(r'(?i)feed|chat|session|workspace|skill|browser|connector|proactivity|onboarding|sprout|\b(?:cron|watcher)\.|会话|技能|浏览器|工作区|定时任务|灵感')
for path in sorted((root / 'internal').rglob('*')):
    if path.is_dir() and path.name in ('recovery', 'turn'):
        errors.append(f'{path.relative_to(root)}: retired runtime package')
    if not path.is_file():
        continue
    rel = path.relative_to(root / 'internal')
    module = rel.parts[0]
    unit = rel.parts[1] if len(rel.parts) > 2 else ''
    # runtime/engine only groups the engine packages, each checked on its own.
    if module == 'runtime' and unit == 'engine':
        unit = rel.parts[2] if len(rel.parts) > 3 and rel.parts[2] in ('builtin', 'dispatch', 'external') else 'engine'
    if rel.parent == Path('features/assistant') and re.fullmatch(r'round\d+_.*_test\.go', path.name):
        errors.append(f"{rel}: name assistant tests after behavior instead of a round number")
    if module == 'shared' and path.suffix == '.go':
        if product.search(str(rel)) or re.search(r'(?i)persona|onboarding|approval|delegation', str(rel)):
            errors.append(f"{rel}: domain package in shared")
        for n, line in enumerate(path.read_text().splitlines(), 1):
            if product.search(line.replace(prefix, "")) or re.search(r'(?i)persona|onboarding|approval|delegation', line):
                errors.append(f"{rel}:{n}: product vocabulary in shared")
    if module == "runtime":
        if unit not in kernel or product.search(str(rel)):
            errors.append(f"{rel}: unknown or domain-specific kernel package")
        for n, line in enumerate(path.read_text().splitlines(), 1):
            if product.search(line.replace(prefix, "")) or re.search(r'["\x60](?:/home/|/Users/|~/|/opt/)', line):
                errors.append(f"{rel}:{n}: product vocabulary or host path in runtime")
    if path.suffix != '.go':
        continue
    if rel.parent == Path('features/tool'):
        errors.append(f'{rel}: features/tool only groups tool subpackages')
    source = path.read_text()
    package = re.search(r'(?m)^package\s+(\w+)', source)
    if package:
        name = package.group(1)
        if path.name.endswith('_test.go'):
            name = name.removesuffix('_test')
        if name not in ('main', path.parent.name):
            errors.append(f"{rel}: package {name} must match directory {path.parent.name}")
    import_blocks = re.findall(r'(?ms)^import\s+(\(.*?\)|[^\n]+)', source)
    if module in ('features', 'capabilities', 'security', 'transport', 'adapters'):
        for block in import_blocks:
            if re.search(r'["\x60]' + re.escape(prefix) + r'runtime/engine/builtin(?:/|["\x60])', block):
                errors.append(f"{rel}: built-in engines are private to bootstrap")
    if path.name.endswith('_test.go'):
        continue
    if module not in allowed:
        errors.append(f"{rel}: unclassified layer")
        continue
    if re.search(r'(?m)^package\s+recovery\b', source):
        errors.append(f'{rel}: retired runtime package')
    if module == "runtime" and unit in ("agent", "builtin") and re.search(r'(?m)^func\s+(?:\([^)]*\)\s*)?Drive\s*\(|^type\s+Stages\b', source):
        errors.append(f"{rel}: legacy agent stage loop")
    imports = []
    for block in import_blocks:
        for dep in re.findall(r'["\x60]([^"\x60]+)["\x60]', block):
            # io/fs and io are stream contracts. net/url and mime are pure parsers.
            # Tests may use real files, process fixtures and loopback servers.
            if module == 'adapters' and unit == 'sqlite' and (
                dep in {'net', 'net/rpc', 'net/smtp', 'net/http/httputil', 'crypto/tls', 'golang.org/x/net/websocket'} or
                (dep == 'net/http' and (rel.name != 'uploads.go' or re.search(r'\bhttp\.(?!DetectContentType\b)', source)))
            ):
                errors.append(f"{rel}: network I/O is forbidden in SQLite")
            if module in ('runtime', 'capabilities') and (
                dep in ('os', 'os/exec', 'io/ioutil', 'syscall', 'net', 'net/rpc', 'net/smtp',
                        'golang.org/x/sys/unix', 'golang.org/x/sys/windows') or
                re.match(r'^(net/http|database/sql)(/|$)', dep)
            ):
                errors.append(f"{rel}: concrete I/O import {dep}")
            if "testdata" in dep.split("/") and "testdata" not in rel.parts:
                errors.append(f"{rel}: production import of test fixture {dep}")
            if dep.startswith(prefix):
                imports.append(dep[len(prefix):])
            elif module in ('shared', 'runtime') and '.' in dep.split('/')[0]:
                errors.append(f"{rel}: expected standard library, got {dep}")
    if path.is_relative_to(root / 'internal/adapters/sqlite') and re.search(
        r'func (?:proactiveTriggerReason|proactiveRetryAt|EvaluateSystemSlot|activityFeedLane|systemSlotLane|feedCandidate)\(|backoff_seconds\s*\*\s*2|local\.Hour\(\)\s*[<>]=?\s*(?:7|22)\b', source):
        errors.append(f'{rel}: automatic admission policy belongs to features')
    if module == 'adapters' and unit == 'sqlite':
        if re.search(r'\b(?:PublicReader|SetPublicReader|ResearchAuthorize|FreshPublicResearch|FreshConnectorResearch|FreshMaintenancePublicV2|checkPublicPages|ProactiveDeliveryReviewer)\b', source):
            errors.append(f'{rel}: live evidence checks belong to the publication service')
        if rel.parts[2] in {'ideas', 'feed', 'transaction', 'goals', 'chat', 'connector'} and re.search(
            r'\b\d+\s*\*\s*time\.(?:Hour|Minute)\b|\.(?:Add|Truncate)\(time\.(?:Minute|Hour)\)|\.Hour\(\)\s*[<>]|\bfunc Quiet\(', source):
            errors.append(f'{rel}: scheduling intervals and quiet hours belong to the domain')
    if module == 'capabilities' and unit == 'connector' and rel.name in {
        'builtin_input.go', 'service_input.go', 'device_output.go'
    } and re.search(r'\bswitch\s+(?:q\.Operation|op|operation)\b|\bcase\s+"[a-z0-9_]+\.[a-z_]+"', source):
        errors.append(f'{rel}: declare operations in the owning connector')
    if rel.parent == Path('features/proactivity/contract') and (
        'shared/telemetry' in imports or re.search(
            r'(?m)^func (?:\([^)]*\) )?(?:ModelPacket|DeliveryModelInput|ModelInput|NextCheck|PrepareContext|'
            r'Project(?:Idea)?History|MaintenanceCandidates|Settle(?:Selection)?|NextEvaluation|Plan(?:Delivery)?|DeliveryTime)\(', source)
    ):
        errors.append(f'{rel}: observation, selection and delivery rules belong to features/proactivity')
    if module == 'features' and unit == 'proactivity' and re.search(
        r'\b(?:IdeaDay|IdeasOnly|IdeasPending|PrepareProactiveIdeaMaintenance|ReviewProactiveIdeas|ProactiveIdeaPreparePrompt)\b', source):
        errors.append(f'{rel}: daily scheduling and preparation belong to features/ideas')
    if module == 'features' and unit == 'assistant' and re.search(
        r'\b(?:memoryMonitor|memoryRetryAfter|nextMemoryReview|memoryDue|memoryPoll)\b|memory/maintain', source):
        errors.append(f'{rel}: maintenance belongs to features/memory')
    if module == 'features' and unit == 'assistant' and re.search(
        r'\b(?:ClaimActivityMonitor|SetActivityTitle|HandoffOnboardingTour|BookkeepingKind|PrepareWire|PlanTopics|GiveSideChatModelTitle)\b', source):
        errors.append(f'{rel}: register background handlers in their owning domains')
    if module == 'features' and unit == 'memory' and re.search(r'time\.(?:NewTicker|After|Sleep)\(', source):
        errors.append(f'{rel}: register maintenance checks with runtime/job')
    if module == 'runtime' and unit == 'job' and re.search(r'\b(?:ideas|goal_bookkeeping|nightly|memoryMonitor)\b', source):
        errors.append(f'{rel}: scheduled jobs must be domain independent')
    if path == root / 'internal/bootstrap/background/periodic.go' and re.search(r'time\.(?:NewTicker|After|Sleep)\(', source):
        errors.append(f'{rel}: register independent checks with runtime/job')
    if any(name in source for name in ('"github.com/spf13/cobra"', '"github.com/spf13/pflag"')) and not path.is_relative_to(root / 'internal/transport/cli'):
        errors.append(f'{path.relative_to(root)}: CLI framework outside transport/cli')
    if re.search(r'^var\s+rootCmd\b', source, re.M):
        errors.append(f'{path.relative_to(root)}: package-level command singleton')
    if path.is_relative_to(root / 'internal/adapters/model') and re.search(r'func\s+[^\n]*(?:SupportsSearch|SearchEndpoint|SearchPublicSources|\bSearch)\s*\(', source):
        errors.append(f'{path.relative_to(root)}: model adapter cannot implement public search')
    if path.is_relative_to(root / 'internal/adapters/search') and re.search(r'"' + re.escape(prefix) + r'(?:adapters/model|shared/model)"', source):
        errors.append(f'{path.relative_to(root)}: search must not depend on model inference')
    for target in imports:
        layer, _, rest = target.partition('/')
        target_unit = rest.removeprefix('engine/').split('/')[0] if layer == 'runtime' else rest.split('/')[0]
        if module == layer == 'features' and unit != 'assistant' and target_unit == 'assistant':
            errors.append(f"{rel}: use features/roles/contract instead of importing the assistant")
        if module == layer == 'features' and unit == 'assistant' and target_unit in {'connectors', 'process', 'delegation', 'tool', 'browser', 'skills'}:
            errors.append(f"{rel}: domain tools must be registered through the role host")
        if module == "runtime" and unit in ("external", "dispatch") and layer != "runtime":
            errors.append(f"{rel}: forbidden engine dependency {target}")
        # Only the two protocol implementations share private process/pipe code.
        if rel.parent in (Path("adapters/agent/codex"), Path("adapters/agent/acp")) and target == "adapters/agent/internal/stdio":
            continue
        if rel.parent == Path("adapters/agent/internal/stdio") and target == "shared/procgroup":
            continue
        if module == "adapters" and unit == "agent" and target != "runtime/engine/external":
            errors.append(f"{rel}: agent drivers require external ports")
        if layer == "runtime" and target_unit == "external" and not (module == "bootstrap" or module == "adapters" and unit == "agent"):
            errors.append(f"{rel}: external engines are private to bootstrap and their drivers")
        if layer == "adapters" and target_unit == "agent" and module != "bootstrap":
            errors.append(f"{rel}: agent drivers belong to bootstrap")
        if module == 'adapters' and unit == 'search' and target != 'capabilities/web':
            errors.append(f"{rel}: search drivers require web ports")
        if layer == 'adapters' and target_unit == 'search' and module != 'bootstrap':
            errors.append(f"{rel}: search factories belong to bootstrap")
        if layer not in allowed[module]:
            errors.append(f"{rel}: {module} cannot import {target}")
        if module == "runtime" and layer == "runtime" and target_unit != unit and target_unit not in kernel.get(unit, set()):
            errors.append(f"{rel}: forbidden kernel dependency {target}")
        if module == layer == 'capabilities' and target_unit != unit:
            errors.append(f"{rel}: inject cross-capability port instead of {target}")
        if module == 'adapters':
            if layer == 'adapters' and unit != target_unit:
                errors.append(f"{rel}: cross-driver dependency {target}")
            if layer == 'adapters' and unit == target_unit == 'connector' and rel.parent != Path('adapters/connector'):
                if rel.parts[2] == 'internal' or not target.startswith('adapters/connector/internal/'):
                    errors.append(f"{rel}: invalid connector dependency {target}")
            if layer == 'features' and not re.fullmatch(r'features/[^/]+/(?:[^/]+/)?contract', target):
                errors.append(f"{rel}: use a domain contract instead of {target}")
        if module == layer == "features" and unit != target_unit and (
            target == "features/tool" or target_unit in {"tools", "registry"} or rest.startswith(target_unit + "/tools")
        ):
            errors.append(f"{rel}: only bootstrap assembles domain tools")
        if module == 'registry' and layer == 'capabilities' and rest not in ('skill', 'connector', 'mcp', 'web'):
            errors.append(f"{rel}: registry requires a package parser")
        if layer == 'registry' and module not in ('bootstrap', 'registry'):
            errors.append(f"{rel}: registry is private to assembly")
for name in ('pgx', 'github.com/jackc/', 'github.com/spf13/viper'):
    if name in (root / 'go.mod').read_text():
        errors.append('go.mod: forbidden dependency remains: ' + name)
for retired in ('internal/features/assistant/action', 'internal/features/execution', 'internal/shared/model', 'internal/shared/state',
                'internal/store', 'internal/extensions',
                'internal/features/chat/state', 'internal/capabilities/automation', 'internal/product', 'internal/contracts', 'internal/harness', 'internal/runtime/guard'):
    if (root / retired).exists():
        errors.append('retired package remains: ' + retired)
if errors:
    print('\n'.join(errors), file=sys.stderr)
    sys.exit(1)
subprocess.run(["go", "run", "./scripts/checkarchitecture"], cwd=root, check=True)
print('Architecture boundaries passed (assembly, domain ports, feature consumers, registry, I/O, shared vocabulary, retired paths and engine dispatch).')
