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
  uninstallStatus = 0, globalShim = false, onPath = true, gitBash = false,
  downloadStatus = 200, redirect } = {}) {
  const paths = platform === 'win32' ? path.win32 : path.posix;
  const prefix = platform === 'win32' ? 'C:\\test prefix' : '/test prefix';
  const binDir = platform === 'win32' ? prefix : paths.join(prefix, 'bin');
  const npm = paths.join(prefix, 'npm-cli.js');
  const node = paths.join(prefix, 'node');
  const temp = paths.join(prefix, 'stripe-setup-test');
  const questions = [];
  const calls = [];
  const downloads = [];
  const writes = [];
  const removed = [];
  const module = {};
  const fakeFs = {
    constants: fs.constants,
    existsSync: p => p === 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe',
    realpathSync: p => p.endsWith('/stripe') && globalShim ? paths.join(prefix, 'lib/node_modules/@stripe/cli/bin/shim.js') : p,
    accessSync() {},
    statSync: () => ({ isFile: () => true }),
    readFileSync: file => file.endsWith('package.json') ? '{"name":"@stripe/cli"}'
      : globalShim ? '"%dp0%\\node_modules\\@stripe\\cli\\bin\\shim.js"' : 'not an npm shim',
    mkdtempSync: () => temp,
    writeFileSync: (file, contents) => writes.push([file, contents.toString()]),
    rmSync: dir => removed.push(dir),
  };
  vm.runInNewContext(source, {
    module, Buffer, AbortSignal,
    async fetch(url) {
      downloads.push(url);
      if (redirect && downloads.length === 1) {
        return new Response(null, { status: 301, headers: { location: redirect } });
      }
      return new Response('fixture installer', { status: downloadStatus });
    },
    console: { log() {}, warn() {} },
    process: {
      platform, execPath: node,
      env: { MSYSTEM: gitBash ? 'MINGW64' : '', PATH: onPath ? binDir : '', SystemRoot: 'C:\\Windows', npm_execpath: npm },
      stdin: { isTTY: true }, stdout: { isTTY: true },
    },
    require: name => ({
      'node:path': paths,
      'node:fs': fakeFs,
      'node:os': { tmpdir: () => prefix },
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

        return { status: args[1] === 'uninstall' ? uninstallStatus : installStatus };
      } },
    })[name],
  });
  let status, error;
  try {
    status = await module.exports([]);
  } catch (err) {
    error = err;
  }
  return { status, error, calls, questions, downloads, writes, removed, temp, node, npm, prefix };
}

test('setup rejects piped consent even without a native binary', () => {
  const shim = path.join(wrapper, 'bin/shim.js');
  const noTerminal = spawnSync(process.execPath, [shim, 'setup'], { encoding: 'utf8', input: 'yes\n' });
  assert.equal(noTerminal.status, 1);
  assert.match(noTerminal.stderr, /interactive terminal/);
});

test('an explicit no, the default, and EOF all decline setup without starting a child process', async () => {
  for (const answers of [['n'], [''], []]) {
    const result = await runSetup({ answers });
    assert.equal(result.status, 0);
    assert.deepEqual(result.calls, []);
    assert.deepEqual(result.downloads, []);
    assert.equal(result.questions.length, 1);
  }
});

test('setup runs the platform installer before offering to remove the global npm shim', async () => {
  for (const [platform, gitBash] of [['linux'], ['darwin'], ['win32', false], ['win32', true]]) {
    const windows = platform === 'win32';
    const file = windows ? 'install.ps1' : 'install.sh';
    const redirect = `https://raw.githubusercontent.com/stripe/stripe-cli/master/scripts/${file}`;
    const result = await runSetup({ platform, gitBash, answers: ['yes', 'y'], globalShim: true, redirect });
    const script = (windows ? path.win32 : path.posix).join(result.temp, file);
    const install = windows
      ? ['C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe', '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'RemoteSigned', '-File', script]
      : ['/bin/sh', script];
    assert.deepEqual(result.downloads, [`https://cli.stripe.com/${file}`, redirect]);
    assert.deepEqual(result.writes, [[script, 'fixture installer']]);
    assert.deepEqual(result.removed, [result.temp]);
    assert.deepEqual(result.calls, [
      install,
      [result.node, result.npm, 'uninstall', '--global', '--prefix', result.prefix, '--ignore-scripts', '@stripe/cli'],
    ]);
    assert.equal(result.questions.length, 2);
    assert.equal(result.status, 0);
  }
});

test('failed downloads and unexpected redirects never run an installer', async () => {
  for (const options of [{ downloadStatus: 404 }, { redirect: 'https://example.com/install.sh' }]) {
    const result = await runSetup({ ...options, globalShim: true });
    assert.match(result.error?.message, /HTTP 404|unexpected installer redirect/);
    assert.equal(result.downloads.length, 1);
    assert.deepEqual(result.writes, []);
    assert.deepEqual(result.calls, []);
  }
});

test('a failed installer never offers npm cleanup and removes the temporary script', async () => {
  const result = await runSetup({ installStatus: 7, globalShim: true });
  assert.equal(result.status, 7);
  assert.equal(result.questions.length, 1);
  assert.equal(result.calls.length, 1);
  assert.deepEqual(result.removed, [result.temp]);
});

test('a global shim not on PATH or owned by another install is left alone', async () => {
  for (const options of [{ onPath: false, globalShim: true }, { onPath: true, globalShim: false }]) {
    const result = await runSetup(options);
    assert.equal(result.status, 0);
    assert.equal(result.questions.length, 1);
    assert.equal(result.calls.length, 1);
  }
});

test('declining npm cleanup keeps the existing shim, and cleanup failures surface', async () => {
  const declined = await runSetup({ globalShim: true, answers: ['y', 'n'] });
  assert.equal(declined.status, 0);
  assert.equal(declined.calls.length, 1);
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
