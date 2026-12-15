'use strict';
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const readline = require('node:readline');

function installerFor(platform, env) {
  switch (platform) {
    case 'darwin':
    case 'linux':
      return {
        shell: path.basename(env.SHELL || '') || 'unknown',
        command: '/bin/sh',
        args: [path.join(__dirname, 'install.sh')],
      };
    case 'win32': {
      const systemPowerShell = env.SystemRoot && path.join(env.SystemRoot,
        'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
      const command = [systemPowerShell, ...(env.PATH || '').split(path.delimiter)
        .filter(dir => path.isAbsolute(dir)).map(dir => path.join(dir, 'pwsh.exe'))]
        .find(file => file && path.isAbsolute(file) && fs.existsSync(file));
      if (!command) throw new Error('PowerShell is required to run setup on Windows.');
      return {
        shell: 'PowerShell',
        command,
        args: ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'RemoteSigned', '-File', path.join(__dirname, 'install.ps1')],
      };
    }
    default:
      throw new Error(`setup is not supported on ${platform}. See https://docs.stripe.com/stripe-cli`);
  }
}

function confirm(question) {
  const prompt = readline.createInterface({ input: process.stdin, output: process.stdout });
  return new Promise(resolve => {
    prompt.once('close', () => resolve(false));
    prompt.question(`${question} [y/N] `, answer => {
      resolve(/^y(es)?$/i.test(answer.trim()));
      prompt.close();
    });
  });
}

function globalNpmInstall() {
  // npm supplies its JavaScript entry point, so no shell or .cmd invocation is needed.
  const execPath = process.env.npm_execpath;
  if (!execPath || !path.isAbsolute(execPath) || !/^(npm|npx)-cli\.js$/i.test(path.basename(execPath))) return;
  const npm = path.join(path.dirname(execPath), 'npm-cli.js');
  const result = spawnSync(process.execPath, [npm, 'prefix', '--global'], {
    encoding: 'utf8', timeout: 5000,
  });
  if (result.status !== 0) return;
  const prefix = result.stdout.trim();
  if (!path.isAbsolute(prefix)) return;

  const windows = process.platform === 'win32';
  const binDir = windows ? prefix : path.join(prefix, 'bin');
  const modules = windows ? path.join(prefix, 'node_modules') : path.join(prefix, 'lib', 'node_modules');
  const pkg = path.join(modules, '@stripe', 'cli');
  const shim = path.join(pkg, 'bin', 'shim.js');
  try {
    const manifest = JSON.parse(fs.readFileSync(path.join(pkg, 'package.json'), 'utf8'));
    if (manifest.name !== '@stripe/cli' || !fs.statSync(shim).isFile()) return;
    const cmd = path.join(binDir, windows ? 'stripe.cmd' : 'stripe');
    if (windows) {
      if (!fs.readFileSync(cmd, 'utf8').includes('"%dp0%\\node_modules\\@stripe\\cli\\bin\\shim.js"')) return;
    } else {
      fs.accessSync(cmd, fs.constants.X_OK);
      if (fs.realpathSync(cmd) !== fs.realpathSync(shim)) return;
    }
    const realBinDir = fs.realpathSync(binDir);
    const onPath = (process.env.PATH || '').split(path.delimiter).some(entry => {
      try {
        return path.isAbsolute(entry) && fs.realpathSync(entry) === realBinDir;
      } catch {
        return false;
      }
    });
    if (onPath) return { npm, prefix };
  } catch {
    // Missing or unfamiliar npm shims must not trigger an uninstall.
  }
}

module.exports = async function setup(args) {
  if (args.length === 1 && ['--help', '-h'].includes(args[0])) {
    console.log('Usage: npx @stripe/cli setup\n\nInstall Stripe CLI using the bundled installer to enable automatic updates by default.');
    return 0;
  }
  if (args.length) throw new Error('usage: npx @stripe/cli setup');

  const { shell, command, args: installArgs } = installerFor(process.platform, process.env);
  console.log(`Detected ${process.platform} (shell: ${shell}).`);
  console.log('The bundled installer installs Stripe CLI, configures PATH, and enables automatic updates by default.');
  if (!process.stdin.isTTY || !process.stdout.isTTY) {
    throw new Error('setup needs an interactive terminal to ask for permission. See https://docs.stripe.com/stripe-cli');
  }
  if (!await confirm(`Run the bundled ${path.basename(installArgs[installArgs.length - 1])} installer?`)) {
    console.log('Installation cancelled.');
    return 0;
  }

  const result = spawnSync(command, installArgs, { stdio: 'inherit' });
  if (result.error) throw new Error(`could not launch the installer: ${result.error.message}`);
  if (result.status !== 0) return result.status ?? 1;

  const globalInstall = globalNpmInstall();
  if (globalInstall && await confirm('A global npm installation of @stripe/cli is on PATH. Remove it to avoid competing binaries?')) {
    const { npm, prefix } = globalInstall;
    const uninstall = spawnSync(process.execPath, [npm, 'uninstall', '--global', '--prefix', prefix, '--ignore-scripts', '@stripe/cli'], {
      stdio: 'inherit',
    });
    if (uninstall.status !== 0) {
      console.warn('Stripe CLI is installed, but npm cleanup failed. Retry with npm uninstall --global @stripe/cli.');
      return uninstall.status ?? 1;
    }
  }
  return 0;
};
