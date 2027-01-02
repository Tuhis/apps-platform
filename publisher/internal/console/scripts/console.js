// The console's only script (docs/04-new-console.md, "The script"). Each page
// works without it. It writes text or loads the page again, and never makes
// HTML from text: the browser would refuse that.

// 1. Times in the person's own zone. The server writes them in UTC.
const full = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' });
const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' });

function words(time, now) {
  const minutes = Math.floor((now - time) / 60_000);
  if (minutes >= 0 && minutes < 60) return minutes === 0 ? 'just now' : minutes === 1 ? '1 minute ago' : `${minutes} minutes ago`;
  // By the calendar, as a day can have 23 or 25 hours.
  const day = (back) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - back).toDateString();
  if (time.toDateString() === day(0)) return `today at ${clock.format(time)}`;
  if (time.toDateString() === day(1)) return `yesterday at ${clock.format(time)}`;
  return full.format(time);
}

function showTimes() {
  for (const e of document.querySelectorAll('time[datetime]')) {
    const time = new Date(e.dateTime);
    if (Number.isNaN(time.getTime())) continue;
    e.textContent = words(time, new Date());
    e.title = full.format(time);
  }
}
showTimes();
setInterval(showTimes, 60_000);

// 2. A button beside what one copies.
for (const pre of document.querySelectorAll('pre[data-copy]')) {
  const button = document.createElement('button');
  button.type = 'button';
  // With words of its own, the button stands for what it copies.
  const label = pre.dataset.copy || 'Copy';
  button.className = pre.dataset.copy ? 'button copy' : 'button quiet copy';
  pre.classList.toggle('unseen', !!pre.dataset.copy);
  button.textContent = label;
  const said = document.createElement('span');
  said.className = 'unseen';
  said.setAttribute('role', 'status');
  button.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(pre.textContent.trim());
      button.textContent = said.textContent = 'Copied';
    } catch {
      pre.classList.remove('unseen');
      getSelection().selectAllChildren(pre);
      button.textContent = said.textContent = 'Selected, now copy it';
    }
    setTimeout(() => { button.textContent = label; said.textContent = ''; }, 3000);
  });
  pre.after(button, said);
}

// Where there is no link yet, the same button makes one. The browser wants to hear
// of the copy during the click, so it gets a promise of the text. If anything
// fails, the form is sent as without the script: the page then has the link, or
// says why there is none.
for (const form of document.querySelectorAll('form[data-make]')) {
  const button = form.querySelector('button');
  const said = document.createElement('span');
  said.className = 'unseen';
  said.setAttribute('role', 'status');
  button.after(said);
  const make = async () => {
    const body = new URLSearchParams(new FormData(form));
    body.set('as', 'text');
    const answer = await fetch(form.action, { method: 'POST', body, redirect: 'error', signal: AbortSignal.timeout(30_000) });
    if (!answer.ok) throw new Error(answer.status);
    return new Blob([await answer.text()], { type: 'text/plain' });
  };
  let link;
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    try {
      link ??= make();
      await Promise.all([link, navigator.clipboard.write([new ClipboardItem({ 'text/plain': link })])]);
      button.textContent = said.textContent = 'Copied';
      // What the page says about it, also on the app's button if this is on Apps.
      for (const e of (form.closest('li') ?? form.closest('.sheet')).querySelectorAll('[data-link]')) e.hidden = e.dataset.link === 'off';
      setTimeout(() => { button.textContent = 'Copy link'; said.textContent = ''; }, 3000);
    } catch {
      form.submit();
    }
  });
}

// 3. Following what changes. The address answers a text that differs when the
// page would.
const { follow, state, busy } = document.querySelector('main').dataset;

// Whatever one has typed or chosen would be lost.
const filledIn = () => [...document.querySelectorAll('input, textarea, select')].some((f) =>
  f.type === 'radio' || f.type === 'checkbox' ? f.checked !== f.defaultChecked
    : f.type === 'select-one' ? !f.options[f.selectedIndex]?.defaultSelected && f.selectedIndex > 0
      : f.type !== 'hidden' && f.value !== '');

// What one has opened is opened again.
const opened = `opened ${location.pathname}`;
function reload() {
  const open = [...document.querySelectorAll('details')].flatMap((d, i) => (d.open ? [i] : []));
  try { sessionStorage.setItem(opened, JSON.stringify(open)); } catch { /* then it is closed */ }
  location.reload();
}
try {
  const open = JSON.parse(sessionStorage.getItem(opened)) ?? [];
  sessionStorage.removeItem(opened);
  document.querySelectorAll('details').forEach((d, i) => { if (open.includes(i)) d.open = true; });
} catch { /* the same */ }

let sending = false; // a form, see 6.
let timer;
let failures = 0;
async function ask() {
  clearTimeout(timer);
  if (document.hidden || sending || failures >= 3) return; // asked again once one looks
  try {
    const answer = await fetch(follow, { cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(30_000) });
    if (!answer.ok) throw new Error(answer.status);
    const now = await answer.text();
    failures = 0;
    if (sending) return; // loading the page again would drop the answer to the form
    if (now !== state && !filledIn()) return reload();
  } catch {
    if (++failures >= 3) return; // perhaps the login has expired
  }
  wait();
}
function wait() {
  clearTimeout(timer);
  timer = setTimeout(ask, busy === undefined ? 60_000 : 5_000);
}
if (follow) {
  wait();
  document.addEventListener('visibilitychange', ask);
}

// 4. Reading a chart: svg[data-chart] with a <rect> for each point, whose
// <title> says it in words.
for (const chart of document.querySelectorAll('svg[data-chart]')) {
  const points = [...chart.querySelectorAll('rect')].filter((r) => r.querySelector('title'));
  if (!points.length) continue;
  const said = document.createElement('p');
  said.className = 'reading';
  said.setAttribute('role', 'status');
  chart.after(said);
  // Screen readers keep the arrow keys for themselves unless it is one of these.
  chart.setAttribute('role', 'application');
  chart.setAttribute('tabindex', '0');
  for (const e of chart.children) e.setAttribute('aria-hidden', 'true');

  let at = -1;
  const read = (i) => {
    if (i === at) return;
    points[at]?.classList.remove('chosen');
    at = i;
    points[at].classList.add('chosen');
    said.textContent = points[at].querySelector('title').textContent;
  };
  const point = (event) => {
    const away = points.map((p) => { const r = p.getBoundingClientRect(); return Math.abs((r.left + r.right) / 2 - event.clientX); });
    read(away.indexOf(Math.min(...away)));
  };
  chart.addEventListener('pointerdown', point);
  chart.addEventListener('pointermove', point);
  chart.addEventListener('focus', () => { if (at < 0 && chart.matches(':focus-visible')) read(points.length - 1); });
  chart.addEventListener('keydown', (event) => {
    const last = points.length - 1;
    const to = { ArrowLeft: at < 0 ? last : Math.max(at - 1, 0), ArrowRight: Math.min(at + 1, last), Home: 0, End: last }[event.key];
    if (to === undefined || event.ctrlKey || event.altKey || event.metaKey) return;
    event.preventDefault();
    read(to);
  });
}

// 5. Finding whom to add while one types. The server does the same after a tap
// on Search (find.go), so that a change here needs one there.
function folded(text) {
  const letters = [], from = [];
  [...text].forEach((c, at) => {
    for (const f of c.toLowerCase().normalize('NFD').replace(/\p{M}/gu, '')) { letters.push(f); from.push(at); }
  });
  return { letters, from };
}
const has = ({ letters }, word, i) => word.every((c, j) => letters[i + j] === c);

for (const picker of document.querySelectorAll('.picker')) {
  const field = picker.querySelector('[type=search]');
  const said = picker.querySelector('[role=status]');
  const drop = picker.querySelector('.drop');
  const list = drop.querySelector('.people');
  const people = [...list.querySelectorAll('button')].map((row, i) => {
    row.id = `person-${i}`;
    row.tabIndex = -1; // the arrow keys get there
    row.setAttribute('role', 'option');
    return { row, names: [...row.querySelectorAll('span > bdi')].map((e) => ({ e, text: e.textContent, ...folded(e.textContent) })) };
  });
  const none = document.createElement('p');
  none.className = 'none';
  none.textContent = 'Nobody matches.';
  none.setAttribute('aria-hidden', 'true'); // said has it
  drop.append(none);
  said.classList.add('unseen');
  list.id = 'people';
  list.setAttribute('role', 'listbox');
  list.setAttribute('aria-label', 'People');
  for (const [name, value] of Object.entries({ role: 'combobox', 'aria-autocomplete': 'list', 'aria-controls': 'people' })) field.setAttribute(name, value);
  picker.classList.add('live');

  let at; // the row that Enter adds
  const choose = (row) => {
    at = row;
    for (const p of people) p.row.setAttribute('aria-selected', p.row === row);
    if (row) field.setAttribute('aria-activedescendant', row.id); else field.removeAttribute('aria-activedescendant');
    row?.scrollIntoView({ block: 'nearest' });
  };
  const open = (yes) => {
    const was = !drop.hidden;
    drop.hidden = !yes;
    field.setAttribute('aria-expanded', yes);
    if (!yes) choose(); else if (!was) drop.scrollIntoView({ block: 'nearest' });
  };

  const mark = (name, words) => {
    const hit = new Set();
    for (const w of words) {
      for (let i = 0; i + w.length <= name.letters.length; i++) if (has(name, w, i)) w.forEach((_, j) => hit.add(name.from[i + j]));
    }
    const parts = [];
    [...name.text].forEach((c, at) => {
      const last = parts.at(-1);
      const is = hit.has(at) || (/\p{M}/u.test(c) && !!last?.is);
      if (last?.is === is) last.text += c; else parts.push({ is, text: c });
    });
    name.e.replaceChildren(...parts.map(({ is, text }) => {
      if (!is) return text;
      const m = document.createElement('mark');
      m.textContent = text;
      return m;
    }));
  };
  const shown = () => people.filter((p) => !p.row.hidden).map((p) => p.row);
  const find = () => {
    const words = field.value.replace(/[()]/g, ' ').split(/\s+/).map((w) => folded(w).letters).filter((w) => w.length);
    for (const p of people) {
      p.row.hidden = !words.every((w) => p.names.some((n) => n.letters.some((_, i) => has(n, w, i))));
      for (const n of p.names) mark(n, words);
    }
    const n = shown().length;
    list.hidden = n === 0;
    none.hidden = n > 0;
    list.scrollTop = 0;
    choose();
    said.textContent = !words.length ? '' : n === 0 ? 'Nobody matches.' : n === 1 ? '1 person matches.' : `${n} people match.`;
  };
  field.addEventListener('input', () => { find(); open(true); });
  // Where the page itself put one into the field, the list waits for a key or a
  // tap, as it would lie over the rest of the panel.
  let quiet = field.autofocus;
  field.addEventListener('focus', () => { if (!quiet) open(true); });
  field.addEventListener('click', () => open(true));
  field.addEventListener('blur', () => { quiet = false; open(false); });
  // A tap on the list leaves the field where it is, or the list would be gone
  // before the tap ends.
  drop.addEventListener('mousedown', (event) => event.preventDefault());
  field.addEventListener('keydown', (event) => {
    if (event.isComposing) return;
    if (event.key === 'Escape' && !drop.hidden) {
      event.preventDefault(); // which would empty the field
      open(false);
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      open(true);
      const rows = shown();
      const i = rows.indexOf(at);
      choose(rows.at(event.key === 'ArrowDown' ? (i + 1) % rows.length : i < 0 ? -1 : i - 1));
    }
  });
  // Enter, and the key for it on a phone, which one also presses to be done with
  // typing. So it adds only whom one has chosen, and chooses if there is just one.
  field.form.addEventListener('submit', (event) => {
    event.preventDefault();
    if (at) return drop.requestSubmit(at);
    open(true);
    const rows = shown();
    if (rows.length === 1) choose(rows[0]);
  });
  find();
  open(!quiet && document.activeElement === field);
}

// 6. A form that takes longer than usual. The browser sends it and shows the
// answer as ever. Only the button that was pressed changes, never its size, and
// only after a while, so that nothing flashes when the answer is quick.
const forms = document.querySelectorAll('form[method=post]');
if (forms.length) {
  const said = document.createElement('p');
  said.className = 'unseen';
  said.setAttribute('role', 'status');

  let button;
  let late;
  let since;
  const settle = () => {
    clearTimeout(late);
    button?.classList.remove('sending');
    said.textContent = '';
    if (sending && follow) wait();
    sending = false;
  };
  document.addEventListener('submit', (event) => {
    if (event.defaultPrevented || (event.submitter?.formMethod || event.target.method) !== 'post') return;
    // Sending it again would drop the first answer. After a while it may be
    // sent again: the browser doesn't say if one has stopped it.
    if (sending && performance.now() - since < 10_000) return event.preventDefault();
    settle();
    document.body.append(said); // now, as it is read out only if it was there before its text
    sending = true;
    since = performance.now();
    button = event.submitter ?? event.target.querySelector('button');
    late = setTimeout(() => {
      button?.classList.add('sending');
      said.textContent = 'Still working on it';
    }, 700);
  });
  // Stopped by hand, or come back to with the browser's own button.
  addEventListener('keydown', (event) => { if (event.key === 'Escape') settle(); });
  addEventListener('pageshow', (event) => { if (event.persisted) settle(); });
}

// 7. Escape closes the panel, like the cross on it. First it does what it does
// in the field, and while a form is under way it stops that.
const close = document.querySelector('.sheet .close');
if (close) {
  addEventListener('keydown', (event) => {
    if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing || sending) return;
    if (event.target.matches?.('[aria-expanded=true]')) return; // its list closes first
    if (event.target.matches?.('input') && event.target.value) return;
    close.click();
  }, true);
}

// 8. Asking for a passkey after joining. Without the script, or if the browser can
// have none on this device, the page leads on.
const question = document.querySelector('[data-passkey=yes]');
if (question) {
  const without = document.querySelector('[data-passkey=no]');
  let can = false;
  try {
    can = await PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable();
  } catch { /* an old browser, or one within a chat */ }
  if (can) {
    without.hidden = true;
    question.hidden = false;
  } else {
    location.replace(without.querySelector('a').href);
  }
}
