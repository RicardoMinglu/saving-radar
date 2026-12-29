'use strict';

const $ = id => document.getElementById(id);
const editor = $('editor');
const ruleDialog = $('ruleDialog');
const ruleForm = $('rules');
const ruleChoices = ruleForm.querySelectorAll('[data-field]');
const rulesKey = 'saving-radar-xhs-rules';
const screenshots = new Map();
const imageFiles = { home: 'home.webp', favorites: 'favorites.webp', paper: 'paper.webp', filters: 'filters.png' };
const fields = ['title', 'body', 'tags'];
const api = '/api/admin/xhs';
let token = '';
let days = [];
let historyDays = [];
let selectedDate = '';
let inArchive = false;
let filter = 'all';
let current = null;
let editing = false;
let beforeRewrite = null;
let loading = false;
let refreshOnClose = false;
let refreshTimer;
let messageTimer;

async function request(method, data, path = '') {
  const headers = {};
  if (token) headers['X-Admin-Token'] = token;
  if (data) headers['Content-Type'] = 'application/json';
  const response = await fetch(api + path, {
    method, headers, cache: 'no-store', body: JSON.stringify(data),
  });
  const result = await response.json().catch(() => ({}));
  if (!response.ok) {
    const error = new Error(result.error || '请求失败，请稍后重试');
    error.status = response.status;
    throw error;
  }
  return result;
}

function message(text, keep = false) {
  const target = editor.open ? $('editorMessage') : $('toast');
  clearTimeout(messageTimer);
  target.textContent = text;
  target.hidden = !text;
  if (!keep) messageTimer = setTimeout(() => { target.hidden = true; }, 2200);
}

function dateLabel(date) {
  const [, month, day] = date.split('-');
  const weekday = new Date(date).getUTCDay();
  return Number(month) + '月' + Number(day) + '日 周' + '日一二三四五六'[weekday];
}

async function load() {
  if (loading) return;
  if (editor.open) {
    refreshOnClose = true;
    return;
  }
  loading = true;
  refreshOnClose = false;
  $('retry').hidden = true;
  $('notice').hidden = !!days.length;
  $('notice').textContent = '正在准备今天的笔记…';
  try {
    const data = await request('GET');
    if (editor.open) {
      refreshOnClose = true;
      return;
    }
    const isNewDay = days[0]?.date !== data.days[0].date;
    days = data.days;
    historyDays = data.history;
    if (isNewDay) selectedDate = days[0].date;
    $('workspace').hidden = false;
    $('login').hidden = $('notice').hidden = true;
    $('ai').hidden = !data.model;
    const effort = data.reasoningEffort === 'xhigh' ? '极高推理' : data.reasoningEffort;
    const modelLabel = [data.model, effort].filter(Boolean).join(' · ');
    $('model').textContent = modelLabel;
    $('modelStatus').textContent = data.model
      ? modelLabel + (data.auto ? ' · 每天自动润色主稿' : ' · 在笔记详情中按需润色')
      : '配置中转站地址和 API Key 后，就能在笔记详情中润色文案。';
    render();
    clearTimeout(refreshTimer);
    const delay = days[0].ai === 'pending' ? 3000 : data.refreshIn + 500;
    refreshTimer = setTimeout(load, delay);
  } catch (error) {
    $('notice').hidden = false;
    $('notice').textContent = error.message;
    if (error.status === 401 || error.status === 403) {
      $('workspace').hidden = true;
      days = historyDays = [];
      $('login').hidden = error.status !== 401;
      $('notice').hidden = !token && error.status === 401;
      token = '';
      if (!$('login').hidden) $('token').focus();
    } else {
      $('retry').hidden = false;
    }
  } finally {
    loading = false;
  }
}

function render() {
  const day = days.find(item => item.date === selectedDate);
  const today = day === days[0];
  $('date').textContent = dateLabel(day.date) + ' · 北京时间';
  $('heading').textContent = inArchive ? '笔记库' : today ? '今天发什么' : '发布计划';
  $('archiveButton').textContent = inArchive ? '返回排期' : '笔记库';
  $('week').hidden = $('board').hidden = inArchive;
  $('archive').hidden = !inArchive;
  if (inArchive) {
    renderArchive();
    return;
  }
  $('week').replaceChildren(...days.map((item, index) => {
    const button = document.createElement('button');
    const number = document.createElement('strong');
    number.textContent = Number(item.date.slice(-2));
    const weekday = dateLabel(item.date).split(' ')[1];
    button.append(index === 0 ? '今天' : index === 1 ? '明天' : weekday, number);
    button.setAttribute('aria-label', dateLabel(item.date));
    button.setAttribute('aria-pressed', String(item === day));
    button.onclick = () => {
      selectedDate = item.date;
      render();
    };
    return button;
  }));
  const main = preview(day, 0, today ? '今日推荐' : '计划发布');
  main.classList.add('featured');
  $('board').replaceChildren(main);
  if (day.notes.length > 1) {
    const options = document.createElement('section');
    options.className = 'options';
    const heading = document.createElement('h2');
    heading.textContent = '备选笔记';
    options.append(heading);
    for (let index = 1; index < day.notes.length; index++) {
      options.append(preview(day, index, day.notes[index].source ? '活动灵感' : '省钱技巧'));
    }
    $('board').append(options);
  }
}

function renderArchive() {
  for (const button of $('archive').querySelectorAll('[data-filter]')) {
    button.setAttribute('aria-pressed', String(button.dataset.filter === filter));
  }
  const list = $('archiveList');
  list.replaceChildren();
  for (const day of [...days, ...historyDays]) {
    day.notes.forEach((note, index) => {
      const status = note.publishedAt ? 'published' : 'draft';
      if (filter === 'all' || filter === status) {
        list.append(preview(day, index, dateLabel(day.date)));
      }
    });
  }
  if (!list.children.length) {
    const empty = document.createElement('p');
    empty.className = 'empty';
    empty.textContent = filter === 'published' ? '发布后，回到笔记详情点「标记已发」' : '暂无待发布的笔记';
    list.append(empty);
  }
}

function preview(day, index, label) {
  const note = day.notes[index];
  const card = $('preview').content.firstElementChild.cloneNode(true);
  const status = note.publishedAt ? '已发布' : inArchive ? '待发布' : '';
  card.querySelector('.meta').textContent = [label, note.category, status].filter(Boolean).join(' · ');
  card.querySelector('.title').textContent = note.title;
  card.querySelector('.lead').textContent = note.body;
  const cover = card.querySelector('.cover');
  cover.loading = 'lazy';
  cover.src = poster(note, 216);
  card.querySelector('.read').onclick = card.querySelector('.open').onclick = () => openNote(day, index);
  card.querySelector('.copy').onclick = () => copy(note, 'full');
  return card;
}

function openNote(day, index) {
  current = { day, index, note: day.notes[index] };
  beforeRewrite = null;
  fill(current.note);
  setEditing(false);
  $('editorMessage').hidden = true;
  const source = current.note.source;
  const aiStatus = { pending: 'GPT 正在润色', fallback: 'GPT 润色未完成，已保留原稿', ready: '已用 GPT 润色' };
  $('source').textContent = [
    dateLabel(day.date), current.note.category,
    source && '选题来自「' + source + '」',
    index === 0 && aiStatus[day.ai],
  ].filter(Boolean).join(' · ');
  editor.showModal();
  editor.querySelector('.scroll').scrollTop = 0;
}

function fill(note) {
  for (const key of fields) {
    $(key).value = $(key + 'Text').textContent = note[key];
  }
  updateCounts();
  updatePoster();
}

function values() {
  return {
    title: $('title').value.trim(),
    body: $('body').value.trim(),
    tags: $('tags').value.trim(),
  };
}

function setEditing(value) {
  editing = value;
  for (const key of fields) {
    $(key).hidden = !editing;
    $(key + 'Text').hidden = editing;
  }
  $('editorName').textContent = beforeRewrite ? '润色预览' : editing ? '编辑笔记' : '笔记详情';
  $('edit').textContent = editing ? '保存' : '编辑';
  $('publish').textContent = editing ? '取消编辑' : current.note.publishedAt ? '撤销已发' : '标记已发';
  $('rewrite').textContent = beforeRewrite ? '撤销润色' : 'GPT 润色';
}

function copyText(note, part) {
  const content = [note.body, note.tags].filter(Boolean).join('\n\n');
  if (part === 'full') return note.title + '\n\n' + content;
  if (part === 'content') return content;
  return note[part];
}

function updateCounts() {
  const note = values();
  const title = Array.from(note.title).length;
  const body = Array.from(copyText(note, 'content')).length;
  $('titleCount').textContent = title + '/20';
  $('bodyCount').textContent = body + '/1000（含话题）';
  $('titleCount').classList.toggle('invalid', title > 20);
  $('bodyCount').classList.toggle('invalid', body > 1000);
}

async function copy(note, part) {
  const text = copyText(note, part);
  if (!text) {
    message('这里还没有内容');
    return;
  }
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const area = $('copyText');
    area.value = text;
    $('manualCopy').showModal();
    area.focus();
    area.select();
    area.setSelectionRange(0, text.length);
    try {
      if (!document.execCommand('copy')) return;
    } catch {
      return;
    }
    $('manualCopy').close();
  }
  message('已复制' + { title: '标题', body: '正文', tags: '话题', content: '正文和话题', full: '全文' }[part]);
}

function setBusy(busy) {
  for (const control of editor.querySelectorAll('button, input, textarea')) {
    control.disabled = busy;
  }
}

async function save(published) {
  const { day, index, note } = current;
  setBusy(true);
  try {
    const saved = await request('PUT', {
      ...values(), date: day.date, index, version: note.version, published,
    });
    Object.assign(day, saved);
    current.note = day.notes[index];
    beforeRewrite = null;
    fill(current.note);
    const feedback = editing ? '已保存' : published ? '已标记为已发布' : '已改为待发布';
    setEditing(false);
    render();
    message(feedback);
  } catch (error) {
    if (error.status === 409 || error.status === 401) refreshOnClose = true;
    message(error.message, true);
  } finally {
    setBusy(false);
  }
}

async function rewrite(rules) {
  if (beforeRewrite && !rules) {
    fill(beforeRewrite.draft);
    const wasEditing = beforeRewrite.editing;
    beforeRewrite = null;
    setEditing(wasEditing);
    message('已恢复润色前的文案');
    return;
  }
  const draft = values();
  setBusy(true);
  message('正在润色…', true);
  try {
    const result = await request('POST', { ...draft, category: current.note.category, rules }, '/rewrite');
    beforeRewrite = { draft, editing };
    fill({ ...current.note, ...result });
    setEditing(true);
    editor.querySelector('.scroll').scrollTop = 0;
    message('请预览文案，点「保存」即可采用');
  } catch (error) {
    message(error.message, true);
  } finally {
    setBusy(false);
  }
}

function updateChoices() {
  for (const button of ruleChoices) {
    const { field, value } = button.dataset;
    button.setAttribute('aria-pressed', String($(field).value === value));
  }
}

function rememberRules(rules) {
  try {
    if (rules && $('rememberRules').checked) {
      localStorage.setItem(rulesKey, JSON.stringify(rules));
    } else {
      localStorage.removeItem(rulesKey);
    }
  } catch {
    $('rememberRules').checked = false;
  }
}

try {
  const saved = JSON.parse(localStorage.getItem(rulesKey));
  if (saved) {
    for (const field of ruleForm.querySelectorAll('[name]')) {
      field.value = saved[field.name] || '';
    }
    $('rememberRules').checked = true;
  }
} catch {
  // Private browsing can disable local storage. The form still works in memory.
}
updateChoices();
ruleForm.oninput = updateChoices;
for (const button of ruleChoices) {
  button.onclick = () => {
    const { field, value } = button.dataset;
    $(field).value = $(field).value === value ? '' : value;
    updateChoices();
  };
}
$('clearRules').onclick = () => {
  ruleForm.reset();
  $('rememberRules').checked = false;
  rememberRules();
  updateChoices();
};
$('customize').onclick = () => {
  ruleDialog.showModal();
  ruleForm.scrollTop = 0;
};
ruleForm.onsubmit = event => {
  event.preventDefault();
  const rules = Object.fromEntries(new FormData(ruleForm));
  rememberRules(rules);
  ruleDialog.close();
  rewrite(rules);
};

function closeEditor() {
  if ($('edit').disabled) return;
  const draft = values();
  if (editing && fields.some(key => draft[key] !== current.note[key]) && !confirm('放弃这次修改？')) return;
  editor.close();
}

$('login').onsubmit = event => {
  event.preventDefault();
  token = $('token').value.trim();
  $('login').reset();
  load();
};
$('retry').onclick = load;
$('archiveButton').onclick = () => {
  inArchive = !inArchive;
  render();
};
$('toolsButton').onclick = () => $('tools').showModal();
for (const button of $('archive').querySelectorAll('[data-filter]')) {
  button.onclick = () => {
    filter = button.dataset.filter;
    renderArchive();
  };
}
for (const button of document.querySelectorAll('dialog .close')) {
  const dialog = button.closest('dialog');
  button.onclick = () => dialog === editor ? closeEditor() : dialog.close();
}
editor.oncancel = event => {
  event.preventDefault();
  closeEditor();
};
editor.onclose = () => {
  current = null;
  if (refreshOnClose) load();
};
$('edit').onclick = () => {
  if (editing) {
    save(!!current.note.publishedAt);
  } else {
    setEditing(true);
    $('title').focus();
  }
};
$('publish').onclick = () => {
  if (editing) {
    beforeRewrite = null;
    fill(current.note);
    setEditing(false);
    message('');
  } else {
    save(!current.note.publishedAt);
  }
};
$('rewrite').onclick = () => rewrite();
for (const button of editor.querySelectorAll('[data-copy]')) {
  button.onclick = () => copy(values(), button.dataset.copy);
}
for (const key of fields) $(key).oninput = updateCounts;
$('title').addEventListener('input', updatePoster);
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && days.length) load();
});
window.addEventListener('pageshow', event => {
  if (event.persisted) load();
});

function updatePoster() {
  const note = { ...current.note, title: $('title').value.trim() };
  const url = poster(note, 1080);
  $('poster').src = $('download').href = url;
  $('download').download = '省钱雷达-' + note.title + '.png';
}

function screenshotFor(note) {
  const isFilterGuide = note.category === '筛选教程' && note.body.includes('外卖') && note.body.includes('美团');
  const key = note.cover || (isFilterGuide ? 'filters' : '');
  if (!Object.hasOwn(imageFiles, key)) return null;
  if (!screenshots.has(key)) {
    const image = new Image();
    image.onload = () => {
      if (days.length) render();
      if (editor.open) updatePoster();
    };
    image.src = '/admin/xhs-' + imageFiles[key];
    screenshots.set(key, image);
  }
  const image = screenshots.get(key);
  return image.naturalWidth ? image : null;
}

function poster(note, width) {
  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = width * 4 / 3;
  const ctx = canvas.getContext('2d');
  ctx.scale(width / 1080, width / 1080);
  const colors = [
    ['#fae2c9', '#bc321c'], ['#d6eee0', '#116949'], ['#d9e8fa', '#1c4c90'],
    ['#faeab7', '#995017'], ['#f5dfe7', '#ac3155'],
  ];
  const screenshot = screenshotFor(note);
  const withFilters = screenshot && !note.cover;
  const withScreen = screenshot && note.cover;
  const [paper, ink] = screenshot ? ['#fff1df', '#d83d24'] : colors[note.category.charCodeAt(0) % colors.length];
  const fonts = '"PingFang SC", "Microsoft YaHei", sans-serif';
  ctx.fillStyle = paper;
  ctx.fillRect(0, 0, 1080, 1440);
  ctx.fillStyle = ink;
  ctx.font = 'bold 54px ' + fonts;
  ctx.fillText(note.category, 84, withScreen ? 106 : 144);
  ctx.fillRect(84, withScreen ? 146 : 186, 912, 4);

  const text = Array.from(note.title);
  const lineLength = withScreen ? 10 : withFilters ? 8 : text.length > 16 ? 7 : 6;
  const lines = [];
  while (text.length) {
    let length = Math.min(lineLength, text.length);
    const separator = text.slice(0, length).findIndex(char => '，。？、！'.includes(char));
    if (separator >= 2 && text.length > length) length = separator + 1;
    if ('，。？、！'.includes(text[length])) length++;
    lines.push(text.splice(0, length).join(''));
  }
  ctx.fillStyle = '#1b1a19';
  if (screenshot) {
    const size = withFilters ? 116 : 94;
    const baseline = withFilters ? 480 - (lines.length - 2) * 72 : 265;
    const step = withFilters ? 142 : 116;
    ctx.font = '800 ' + size + 'px ' + fonts;
    lines.forEach((line, i) => ctx.fillText(line, 84, baseline + i * step, 912));
    const top = withFilters ? 715 : baseline + (lines.length - 1) * step + 60;
    const maxHeight = withFilters ? 561 : 1440 - top - 64;
    const scale = Math.min(960 / screenshot.naturalWidth, maxHeight / screenshot.naturalHeight);
    const screenWidth = screenshot.naturalWidth * scale;
    const screenHeight = screenshot.naturalHeight * scale;
    ctx.shadowColor = 'rgba(110, 62, 22, 0.16)';
    ctx.shadowBlur = 24;
    ctx.shadowOffsetY = 10;
    ctx.drawImage(screenshot, (1080 - screenWidth) / 2, top, screenWidth, screenHeight);
    ctx.shadowColor = 'transparent';
    if (withFilters) {
      ctx.fillStyle = ink;
      ctx.font = 'bold 52px ' + fonts;
      ctx.fillText('省钱雷达', 84, 1370);
    }
    return canvas.toDataURL('image/png');
  }
  ctx.font = '800 138px ' + fonts;
  lines.forEach((line, i) => ctx.fillText(line, 84, 590 - (lines.length - 2) * 83 + i * 166, 912));

  ctx.fillStyle = ink;
  ctx.beginPath();
  ctx.arc(860, 1150, 130, 0, Math.PI * 2);
  ctx.fill();
  ctx.fillStyle = paper;
  ctx.textAlign = 'center';
  ctx.font = 'bold 172px ' + fonts;
  ctx.fillText('¥', 860, 1210);
  ctx.textAlign = 'start';
  ctx.fillStyle = ink;
  ctx.font = 'bold 62px ' + fonts;
  ctx.fillText('省钱雷达', 84, 1290);
  return canvas.toDataURL('image/png');
}

load();
