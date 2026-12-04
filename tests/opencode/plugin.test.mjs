import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, '../..');
const packageJsonPath = path.join(repoRoot, 'package.json');
const indexPath = path.join(repoRoot, 'index.js');

async function importPlugin() {
  return import(pathToFileURL(indexPath).href);
}

test('package.json manifest and cross-agent invariants', async () => {
  const pkg = JSON.parse(fs.readFileSync(packageJsonPath, 'utf8'));
  const claudeManifest = JSON.parse(
    fs.readFileSync(path.join(repoRoot, '.claude-plugin', 'plugin.json'), 'utf8'),
  );
  const agyManifest = JSON.parse(
    fs.readFileSync(path.join(repoRoot, '.antigravity-plugin', 'plugin.json'), 'utf8'),
  );

  assert.equal(pkg.name, 'atlctl');
  assert.equal(pkg.type, 'module');
  assert.equal(pkg.main, './index.js');
  assert.equal(pkg.exports?.['.'], './index.js');

  assert.equal(Object.keys(pkg.dependencies ?? {}).length, 0);
  assert.equal(pkg.version, claudeManifest.version);
  assert.equal(pkg.version, agyManifest.version);

  assert.ok(Array.isArray(pkg.files), 'package.json must declare files');
  for (const required of ['index.js', 'skills', 'scripts/install.sh', 'scripts/install.ps1']) {
    assert.ok(pkg.files.includes(required), `package.json files must include ${required}`);
  }
  for (const rel of pkg.files) {
    assert.ok(
      fs.existsSync(path.join(repoRoot, rel)),
      `package.json files entry must exist on disk: ${rel}`,
    );
  }

  // Existing harnesses rely on bare frontmatter names in skills/*/SKILL.md.
  const { parseFrontmatter } = await importPlugin();
  const cliSkill = parseFrontmatter(
    fs.readFileSync(path.join(repoRoot, 'skills', 'cli', 'SKILL.md'), 'utf8'),
  );
  const setupSkill = parseFrontmatter(
    fs.readFileSync(path.join(repoRoot, 'skills', 'setup', 'SKILL.md'), 'utf8'),
  );
  assert.equal(cliSkill.frontmatter.name, 'cli');
  assert.equal(setupSkill.frontmatter.name, 'setup');

  // Avoid auto-discovery double-loading when OpenCode opens this repository directly.
  assert.equal(fs.existsSync(path.join(repoRoot, '.opencode', 'plugins')), false);
});

test('parseFrontmatter handles LF, CRLF, BOM, quotes, block scalars, and plain markdown', async () => {
  const { parseFrontmatter } = await importPlugin();

  const crlfBom = '\uFEFF---\r\nname: setup\r\ndescription: "Line one\r\n  line two"\r\n---\r\n# Body\r\n';
  const parsedCrlf = parseFrontmatter(crlfBom);
  assert.equal(parsedCrlf.frontmatter.name, 'setup');
  assert.equal(parsedCrlf.frontmatter.description, 'Line one line two');
  assert.equal(parsedCrlf.content, '# Body\r\n');

  const singleQuoted = "---\nname: demo\ndescription: 'Foo\n  bar'\n---\nHello\n";
  assert.equal(parseFrontmatter(singleQuoted).frontmatter.description, 'Foo bar');

  const folded = '---\nname: folded\ndescription: >\n  First line\n  second line\n---\nBody\n';
  assert.equal(parseFrontmatter(folded).frontmatter.description, 'First line second line');

  const literal = '---\nname: literal\ndescription: |-\n  Alpha\n  Beta\n---\nBody\n';
  assert.equal(parseFrontmatter(literal).frontmatter.description, 'Alpha Beta');

  const unbalanced = '---\nname: odd\ndescription: "Keep unbalanced\n---\nBody\n';
  assert.equal(parseFrontmatter(unbalanced).frontmatter.description, '"Keep unbalanced');

  const plain = '\uFEFF# Just Markdown\n\nNo frontmatter here.\n';
  const parsedPlain = parseFrontmatter(plain);
  assert.deepEqual(parsedPlain.frontmatter, {});
  assert.equal(parsedPlain.content, '# Just Markdown\n\nNo frontmatter here.\n');
});

test('setup registers real atlctl skills matching OpenCode v2 Skill.Info schema', async () => {
  const { default: plugin } = await importPlugin();
  assert.equal(plugin.id, 'atlctl');

  const addedSkills = [];
  const addedCommands = [];
  await plugin.setup({
    skill: {
      transform: async (cb) => {
        cb({ add: (s) => addedSkills.push(s) });
      },
    },
    command: {
      transform: async (cb) => {
        cb({ add: (c) => addedCommands.push(c) });
      },
    },
    session: { prompt: async () => {} },
  });

  assert.deepEqual(
    addedSkills.map((s) => s.id),
    ['atlctl-cli', 'atlctl-setup'],
  );

  const allowedKeys = new Set(['id', 'name', 'description', 'path', 'content']);
  for (const skill of addedSkills) {
    const dirName = skill.id.replace(/^atlctl-/, '');
    assert.equal(skill.name, skill.id);
    assert.ok(path.isAbsolute(skill.path), `expected absolute path, got ${skill.path}`);
    assert.ok(fs.existsSync(skill.path), `expected existing path: ${skill.path}`);
    assert.ok(
      skill.path.endsWith(path.join('skills', dirName, 'SKILL.md')),
      `unexpected skill path: ${skill.path}`,
    );
    assert.equal(typeof skill.description, 'string');
    assert.ok(skill.description.length > 0);
    assert.equal(typeof skill.content, 'string');
    assert.ok(skill.content.trim().length > 0);
    assert.equal(skill.content.startsWith('---'), false);
    assert.equal('location' in skill, false);
    assert.equal('slash' in skill, false);
    for (const key of Object.keys(skill)) {
      assert.ok(allowedKeys.has(key), `unexpected Skill.Info key: ${key}`);
    }
  }

  assert.equal(addedCommands.length, 1);
  assert.equal(addedCommands[0].name, 'atlctl-setup');
});

test('skill transform replays cleanly without mutation leakage', async () => {
  const { default: plugin } = await importPlugin();
  let capturedTransform = null;

  await plugin.setup({
    skill: {
      transform: async (cb) => {
        capturedTransform = cb;
      },
    },
  });

  assert.equal(typeof capturedTransform, 'function');

  const firstRun = [];
  capturedTransform({ add: (s) => firstRun.push(s) });
  assert.equal(firstRun.length, 2);
  const originalName = firstRun[0].name;
  const originalContent = firstRun[0].content;
  firstRun[0].name = 'MUTATED';
  firstRun[0].content = 'CORRUPTED';

  const secondRun = [];
  capturedTransform({ add: (s) => secondRun.push(s) });
  assert.equal(secondRun.length, 2);
  assert.equal(secondRun[0].name, originalName);
  assert.equal(secondRun[0].content, originalContent);
});

test('loadSkills handles synthetic directories, hidden dirs, missing frontmatter, and empty description', async () => {
  const { loadSkills } = await importPlugin();
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'atlctl-opencode-test-'));
  try {
    const skillsRoot = path.join(tmpDir, 'skills');
    fs.mkdirSync(path.join(skillsRoot, '.hidden'), { recursive: true });
    fs.writeFileSync(path.join(skillsRoot, '.hidden', 'SKILL.md'), '---\nname: hidden\n---\nNo\n');

    fs.mkdirSync(path.join(skillsRoot, 'no-skill-file'), { recursive: true });
    fs.writeFileSync(path.join(skillsRoot, 'no-skill-file', 'README.md'), '# Ignore\n');

    fs.mkdirSync(path.join(skillsRoot, 'plain'), { recursive: true });
    fs.writeFileSync(path.join(skillsRoot, 'plain', 'SKILL.md'), '# Plain Skill\n\nBody.\n');

    fs.mkdirSync(path.join(skillsRoot, 'empty-desc'), { recursive: true });
    fs.writeFileSync(
      path.join(skillsRoot, 'empty-desc', 'SKILL.md'),
      '---\nname: empty-desc\ndescription: ""\n---\nBody.\n',
    );

    fs.mkdirSync(path.join(skillsRoot, 'crlf'), { recursive: true });
    fs.writeFileSync(
      path.join(skillsRoot, 'crlf', 'SKILL.md'),
      '\uFEFF---\r\nname: crlf\r\ndescription: "Windows line"\r\n---\r\n# CRLF\r\n',
    );

    const skills = loadSkills(skillsRoot);
    assert.deepEqual(
      skills.map((s) => s.id),
      ['atlctl-crlf', 'atlctl-empty-desc', 'atlctl-plain'],
    );

    const crlfSkill = skills.find((s) => s.id === 'atlctl-crlf');
    assert.equal(crlfSkill.description, 'Windows line');
    assert.equal(crlfSkill.content, '# CRLF\r\n');
    assert.equal(crlfSkill.path, path.join(skillsRoot, 'crlf', 'SKILL.md'));

    const emptyDescSkill = skills.find((s) => s.id === 'atlctl-empty-desc');
    assert.equal('description' in emptyDescSkill, false);
    assert.equal(emptyDescSkill.content, 'Body.\n');

    const plainSkill = skills.find((s) => s.id === 'atlctl-plain');
    assert.equal('description' in plainSkill, false);
    assert.equal(plainSkill.content, '# Plain Skill\n\nBody.\n');

    assert.deepEqual(loadSkills(path.join(tmpDir, 'does-not-exist')), []);
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('setup isolates errors from hostile editor.add, failing command transform, and partial ctx', async () => {
  const { default: plugin } = await importPlugin();
  const logged = [];
  const origError = console.error;
  console.error = (...args) => logged.push(args);

  try {
    const survivedSkills = [];
    const addedCommands = [];
    await plugin.setup({
      skill: {
        transform: async (cb) => {
          cb({
            add: (skill) => {
              if (skill.id === 'atlctl-cli') throw new Error('simulated schema error');
              survivedSkills.push(skill.id);
            },
          });
        },
      },
      command: {
        transform: async (cb) => {
          cb({ add: (cmd) => addedCommands.push(cmd.name) });
        },
      },
    });
    assert.deepEqual(survivedSkills, ['atlctl-setup']);
    assert.deepEqual(addedCommands, ['atlctl-setup']);

    const skillsWhenCmdFails = [];
    await plugin.setup({
      skill: {
        transform: async (cb) => {
          cb({ add: (s) => skillsWhenCmdFails.push(s.id) });
        },
      },
      command: {
        transform: async () => {
          throw new Error('command registry unavailable');
        },
      },
    });
    assert.deepEqual(skillsWhenCmdFails, ['atlctl-cli', 'atlctl-setup']);
    assert.ok(logged.length >= 2);

    await plugin.setup(null);
    await plugin.setup({});
    await plugin.setup({ skill: {} });
  } finally {
    console.error = origError;
  }
});

test('setup registers /atlctl-setup command and forwards prompt, args, attachments, and delivery', async () => {
  const { default: plugin } = await importPlugin();
  const commands = [];
  const promptCalls = [];

  await plugin.setup({
    command: {
      transform: async (cb) => {
        cb({ add: (cmd) => commands.push(cmd) });
      },
    },
    session: {
      prompt: async (input) => {
        promptCalls.push(input);
      },
    },
  });

  assert.equal(commands.length, 1);
  const cmd = commands[0];
  assert.equal(cmd.name, 'atlctl-setup');
  assert.equal(typeof cmd.description, 'string');
  assert.ok(cmd.description.length > 0);
  assert.equal(typeof cmd.execute, 'function');

  await cmd.execute({
    sessionID: 's1',
    prompt: { text: '', attachments: [{ id: 'a1' }] },
    delivery: 'steer',
  });
  assert.equal(promptCalls.length, 1);
  assert.equal(promptCalls[0].sessionID, 's1');
  assert.deepEqual(promptCalls[0].attachments, [{ id: 'a1' }]);
  assert.equal(promptCalls[0].delivery, 'steer');
  assert.match(promptCalls[0].text, /atlctl-setup/);

  await cmd.execute({
    sessionID: 's2',
    prompt: { text: '  profile work  ' },
    delivery: 'queue',
  });
  assert.equal(promptCalls.length, 2);
  assert.equal(promptCalls[1].sessionID, 's2');
  assert.equal(promptCalls[1].delivery, 'queue');
  assert.ok(promptCalls[1].text.endsWith('\n\nprofile work'));

  const noSessionCommands = [];
  await plugin.setup({
    command: {
      transform: async (cb) => {
        cb({ add: (c) => noSessionCommands.push(c) });
      },
    },
  });
  await noSessionCommands[0].execute({ sessionID: 's3', prompt: { text: '' }, delivery: 'steer' });
});
