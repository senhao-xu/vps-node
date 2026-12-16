const KEY_PLACEHOLDER = '<agent_key>'
const DOCKER_IMAGE = 'ghcr.io/senhao-xu/vps-node-agent:latest'
const DOCKER_CONTAINER = 'panel-agent'

function keyOrPlaceholder(key: string): string {
  return key === '' ? KEY_PLACEHOLDER : key
}

function shellQuote(value: string): string {
  return "'" + value.replaceAll("'", "'\\''") + "'"
}

function commented(lines: string[]): string[] {
  return lines.map(line => `# ${line}`)
}

export function binaryUninstallCommand(): string {
  return [
    'systemctl stop panel-agent.service',
    'systemctl disable panel-agent.service',
    'rm -f /etc/systemd/system/panel-agent.service',
    'systemctl daemon-reload',
    'rm -f /usr/local/bin/panel-agent',
    'rm -rf /etc/panel-agent',
  ].join('\n')
}

export function dockerUninstallCommand(): string {
  return [
    `docker stop ${DOCKER_CONTAINER}`,
    `docker rm ${DOCKER_CONTAINER}`,
    `docker rmi ${DOCKER_IMAGE}`,
  ].join('\n')
}

export function binaryInstallCommand(origin: string, serverId: number, key: string): string {
  const resolved = keyOrPlaceholder(key)
  return [
    '(',
    '  set -eu',
    '  installer=$(mktemp)',
    `  trap 'rm -f "$installer"' EXIT`,
    `  curl -fsSL ${shellQuote(`${origin}/install-agent.sh`)} -o "$installer"`,
    `  PANEL_URL=${shellQuote(origin)} SERVER_ID=${shellQuote(String(serverId))} AGENT_KEY=${shellQuote(resolved)} sh "$installer"`,
    ')',
    '',
    '# 卸载：取消注释后逐行执行（停止并移除服务、二进制与配置目录）',
    ...commented(binaryUninstallCommand().split('\n')),
  ].join('\n')
}

export function dockerInstallCommand(origin: string, serverId: number, key: string): string {
  const resolved = keyOrPlaceholder(key)
  // 复用卸载命令作为前置清理：更新/重装时先移除旧容器与镜像再重建，全新安装时因 || true 自动跳过
  const cleanup = dockerUninstallCommand().split('\n').map(line => `${line} 2>/dev/null || true`)
  return [
    '# 更新/重装：先清理旧容器与镜像再重建；全新安装时以下清理自动跳过',
    ...cleanup,
    `docker run -d --name ${DOCKER_CONTAINER} --init --restart unless-stopped \\`,
    '  --network host \\',
    '  --cap-add NET_RAW \\',
    '  -v panel-agent-data:/data \\',
    `  -e AGENT_PANEL_URL=${shellQuote(origin)} \\`,
    `  -e AGENT_SERVER_ID=${shellQuote(String(serverId))} \\`,
    `  -e AGENT_KEY=${shellQuote(resolved)} \\`,
    `  ${DOCKER_IMAGE}`,
  ].join('\n')
}
