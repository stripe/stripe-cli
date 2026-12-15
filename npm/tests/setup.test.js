'use strict';
const assert = require('node:assert/strict');
const { spawnSync } = require('node:child_process');
const { EventEmitter } = require('node:events');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const wrapper = path.resolve(__dirname, '../wrapper');
const source = fs.readFileSync(path.join(wrapper, 'scripts/setup.js'), 'utf8');

async function runSetup({ platform = 'linux', answers = ['y'], installStatus = 0,
  uninstallStatus = 0, globalShim = false, onPath = true, interactive = true } = {}) {
  const paths = platform === 'win32' ? path.win32 : path.posix;
  const prefix = platform === 'win32' ? 'C:\\test prefix' : '/test prefix';
  const binDir = platform === 'win32' ? prefix : paths.join(prefix, 'bin');
  const npm = paths.join(prefix, 'npm-cli.js');
  const node = paths.join(prefix, 'node');
  const scripts = paths.join(prefix, 'wrapper', 'scripts');
  const questions = [];
  const calls = [];
  const module = {};
  const fakeFs = {
    constants: fs.constants,
    existsSync: p => p === 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe',
    realpathSync: p => p.endsWith('/stripe') && globalShim ? paths.join(prefix, 'lib/node_modules/@stripe/cli/bin/shim.js') : p,
    accessSync() {},
    statSync: () => ({ isFile: () => true }),
    readFileSync: file => file.endsWith('package.json') ? '{"name":"@stripe/cli"}'
      : globalShim ? '"%dp0%\\node_modules\\@stripe\\cli\\bin\\shim.js"' : 'not an npm shim',
  };
  vm.runInNewContext(source, {
    __dirname: scripts,
    module,
    console: { log() {}, warn() {} },
    process: {
      platform, execPath: node,
      env: { SHELL: '/bin/fish', PATH: onPath ? binDir : '', SystemRoot: 'C:\\Windows', npm_execpath: npm },
      stdin: { isTTY: interactive }, stdout: { isTTY: interactive },
    },
    require: name => ({
      'node:path': paths,
      'node:fs': fakeFs,
      'node:readline': { createInterface: () => Object.assign(new EventEmitter(), {
        question(question, answer) {
          questions.push(question);
          if (answers.length) answer(answers.shift());
          else this.close();
        },
        close() { this.emit('close'); },
      }) },
      'node:child_process': { spawnSync(command, args) {
        calls.push([command, ...args]);
        if (args[1] === 'prefix') return { status: 0, stdout: `${prefix}\n` };
        return { status: args[1] === 'uninstall' ? uninstallStatus : installStatus };
      } },
    })[name],
  });
  const status = await module.exports([]);
  return { status, calls, questions, scripts, node, npm, prefix };
}

test('setup help and noninteractive rejection do not require a native binary', () => {
  const shim = path.join(wrapper, 'bin/shim.js');
  const help = spawnSync(process.execPath, [shim, 'setup', '--help'], { encoding: 'utf8' });
  assert.equal(help.status, 0);
  assert.match(help.stdout, /Usage: npx @stripe\/cli setup/);
  const noTerminal = spawnSync(process.execPath, [shim, 'setup'], { encoding: 'utf8', input: 'yes\n' });
  assert.equal(noTerminal.status, 1);
  assert.match(noTerminal.stderr, /interactive terminal/);
});

for (const answers of [['n'], [''], []]) {
  test(`declining setup (${JSON.stringify(answers)}) never starts a child process`, async () => {
    const result = await runSetup({ answers });
    assert.equal(result.status, 0);
    assert.deepEqual(result.calls, []);
    assert.equal(result.questions.length, 1);
  });
}

for (const platform of ['linux', 'darwin', 'win32']) {
  test(`${platform}: runs the local installer before offering to remove the global npm shim`, async () => {
    const result = await runSetup({ platform, answers: ['yes', 'y'], globalShim: true });
    const install = platform === 'win32'
      ? ['C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe', '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'RemoteSigned', '-File', `${result.scripts}\\install.ps1`]
      : ['/bin/sh', `${result.scripts}/install.sh`];
    assert.deepEqual(result.calls, [
      install,
      [result.node, result.npm, 'prefix', '--global'],
      [result.node, result.npm, 'uninstall', '--global', '--prefix', result.prefix, '--ignore-scripts', '@stripe/cli'],
    ]);
    assert.equal(result.questions.length, 2);
    assert.equal(result.status, 0);
  });
}

test('a failed installer never checks for or uninstalls the npm shim', async () => {
  const result = await runSetup({ installStatus: 7, globalShim: true });
  assert.equal(result.status, 7);
  assert.equal(result.calls.length, 1);
});

test('a global shim not on PATH or owned by another install is left alone', async () => {
  for (const options of [{ onPath: false, globalShim: true }, { onPath: true, globalShim: false }]) {
    const result = await runSetup(options);
    assert.equal(result.status, 0);
    assert.equal(result.questions.length, 1);
    assert.equal(result.calls.length, 2);
  }
});

test('declining npm cleanup keeps the existing shim, and cleanup failures surface', async () => {
  const declined = await runSetup({ globalShim: true, answers: ['y', 'n'] });
  assert.equal(declined.status, 0);
  assert.equal(declined.calls.length, 2);
  const failed = await runSetup({ globalShim: true, answers: ['y', 'y'], uninstallStatus: 3 });
  assert.equal(failed.status, 3);
});

for (const shell of ['', '/bin/fish']) {
  test(`install.sh configures PATH with SHELL=${shell || '(unset)'}`, { skip: process.platform === 'win32' }, t => {
    const root = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'cli-profile-'));
    t.after(() => fs.rmSync(root, { recursive: true, force: true }));
    const installDir = path.join(root, "install ' $path");
    const env = { ...process.env, HOME: root, STRIPE_INSTALL_DIR: installDir, XDG_CONFIG_HOME: path.join(root, 'config') };
    delete env.SHELL;
    if (shell) env.SHELL = shell;
    const installer = fs.readFileSync(path.resolve(__dirname, '../../scripts/install.sh'), 'utf8');
    const script = installer.replace(/\nmain\n$/, '\nsetup_path\nsetup_path\n');
    assert.notEqual(script, installer);
    const run = spawnSync('/bin/sh', [], { input: script, encoding: 'utf8', env });
    assert.equal(run.status, 0, run.stderr);
    if (shell) {
      const profile = fs.readFileSync(path.join(env.XDG_CONFIG_HOME, 'fish/config.fish'), 'utf8');
      assert.equal(profile, `\nset -gx PATH '${installDir.replace("'", "\\'")}' $PATH\n`);
    } else {
      const read = spawnSync('/bin/sh', ['-c', '. "$HOME/.profile"; printf "%s" "$PATH"'], { encoding: 'utf8', env });
      assert.equal(read.status, 0, read.stderr);
      assert.equal(read.stdout, `${installDir}:${env.PATH}`);
    }
  });
}
