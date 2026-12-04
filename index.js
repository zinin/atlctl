import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const defaultSkillsDir = path.join(__dirname, 'skills');

const SETUP_COMMAND_NAME = 'atlctl-setup';
const SETUP_COMMAND_DESCRIPTION =
  'Install or update atlctl, configure Jira/Confluence Data Center profiles, and run atlctl doctor';
const SETUP_PROMPT_BASE =
  'Load the `atlctl-setup` skill and follow its steps to install, configure, and verify `atlctl`.';

/**
 * Extract top-level YAML frontmatter keys and return the stripped body.
 * Supports LF/CRLF line endings, optional UTF-8 BOM, single/double-quoted
 * multi-line continuations, and YAML block scalars (> / |).
 */
export function parseFrontmatter(raw) {
  const text = raw.charCodeAt(0) === 0xfeff ? raw.slice(1) : raw;
  const match = text.match(/^---\r?\n(?:([\s\S]*?)\r?\n)?---(?:\r?\n|$)([\s\S]*)$/);
  if (!match) {
    return { frontmatter: {}, content: text };
  }

  const frontmatter = {};
  let lastKey = null;

  for (const rawLine of (match[1] ?? '').split('\n')) {
    const line = rawLine.replace(/\r$/, '');
    if (/^\s*#/.test(line)) {
      continue;
    }
    const colonIdx = line.indexOf(':');
    if (colonIdx > 0 && !/^\s/.test(line)) {
      const key = line.slice(0, colonIdx).trim();
      const value = line.slice(colonIdx + 1).trim();
      frontmatter[key] = /^(>[+-]?|\|[+-]?)$/.test(value) ? '' : value;
      lastKey = key;
    } else if (lastKey !== null && line.trim() !== '') {
      frontmatter[lastKey] = `${frontmatter[lastKey]} ${line.trim()}`.trim();
    }
  }

  for (const key of Object.keys(frontmatter)) {
    frontmatter[key] = frontmatter[key].replace(/^(["'])([\s\S]*)\1$/, '$2');
  }

  return { frontmatter, content: match[2] };
}

/**
 * Load all skills from `<skillsDir>/<name>/SKILL.md` as OpenCode v2 Skill.Info objects.
 */
export function loadSkills(skillsDir = defaultSkillsDir) {
  if (!fs.existsSync(skillsDir)) {
    return [];
  }

  const entries = fs
    .readdirSync(skillsDir, { withFileTypes: true })
    .filter((entry) => entry.isDirectory() && !entry.name.startsWith('.'))
    .sort((a, b) => a.name.localeCompare(b.name, 'en'));

  const skills = [];
  for (const entry of entries) {
    const skillPath = path.resolve(skillsDir, entry.name, 'SKILL.md');
    if (!fs.existsSync(skillPath)) {
      continue;
    }

    const { frontmatter, content } = parseFrontmatter(fs.readFileSync(skillPath, 'utf8'));
    const id = `atlctl-${entry.name}`;
    const description =
      typeof frontmatter.description === 'string' ? frontmatter.description.trim() : '';

    const skill = {
      id,
      name: id,
      ...(description ? { description } : {}),
      path: skillPath,
      content,
    };
    skills.push(skill);
  }

  return skills;
}

async function setup(ctx) {
  if (!ctx || typeof ctx !== 'object') {
    return;
  }

  if (typeof ctx.skill?.transform === 'function') {
    try {
      const skills = loadSkills(defaultSkillsDir);
      await ctx.skill.transform((editor) => {
        for (const skill of skills) {
          try {
            editor.add({ ...skill });
          } catch (err) {
            console.error(`[atlctl] skill "${skill.id}" rejected by host, skipping:`, err);
          }
        }
      });
    } catch (err) {
      console.error('[atlctl] skill registration failed:', err);
    }
  }

  if (typeof ctx.command?.transform === 'function') {
    try {
      await ctx.command.transform((editor) => {
        try {
          editor.add({
            name: SETUP_COMMAND_NAME,
            description: SETUP_COMMAND_DESCRIPTION,
            execute: async ({ sessionID, prompt, delivery } = {}) => {
              if (typeof ctx.session?.prompt !== 'function') {
                return;
              }
              const promptFields =
                prompt && typeof prompt === 'object' && !Array.isArray(prompt) ? prompt : {};
              const extra =
                typeof promptFields.text === 'string' ? promptFields.text.trim() : '';
              await ctx.session.prompt({
                ...promptFields,
                sessionID,
                text: extra ? `${SETUP_PROMPT_BASE}\n\n${extra}` : SETUP_PROMPT_BASE,
                ...(delivery !== undefined ? { delivery } : {}),
              });
            },
          });
        } catch (err) {
          console.error(`[atlctl] command "${SETUP_COMMAND_NAME}" rejected by host, skipping:`, err);
        }
      });
    } catch (err) {
      console.error('[atlctl] command registration failed:', err);
    }
  }
}

export default {
  id: 'atlctl',
  setup,
};
