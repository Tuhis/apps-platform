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
  button.className = 'button quiet copy';
  button.textContent = 'Copy';
  const said = document.createElement('span');
  said.className = 'unseen';
  said.setAttribute('role', 'status');
  button.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(pre.textContent.trim());
      button.textContent = said.textContent = 'Copied';
    } catch {
      getSelection().selectAllChildren(pre);
      button.textContent = said.textContent = 'Selected, now copy it';
    }
    setTimeout(() => { button.textContent = 'Copy'; said.textContent = ''; }, 3000);
  });
  pre.after(button, said);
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
  const list = picker.querySelector('fieldset');
  const people = [...list.querySelectorAll('label')].map((row) => ({
    row, radio: row.querySelector('input'),
    names: [...row.querySelectorAll('span > bdi')].map((e) => ({ e, text: e.textContent, ...folded(e.textContent) })),
  }));
  picker.querySelector('[formmethod]').remove();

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
  const shown = () => people.filter((p) => !p.row.hidden);
  const find = () => {
    const words = field.value.replace(/[()]/g, ' ').split(/\s+/).map((w) => folded(w).letters).filter((w) => w.length);
    for (const p of people) {
      p.row.hidden = !words.every((w) => p.names.some((n) => n.letters.some((_, i) => has(n, w, i))));
      if (p.row.hidden) p.radio.checked = false; // nobody is added unseen
      for (const n of p.names) mark(n, words);
    }
    const n = shown().length;
    list.hidden = n === 0;
    list.scrollTop = 0;
    said.textContent = !words.length ? '' : n === 0 ? 'Nobody matches.' : n === 1 ? '1 person matches.' : `${n} people match.`;
  };
  field.addEventListener('input', find);
  field.addEventListener('keydown', (event) => {
    if (event.key !== 'Enter' || event.isComposing) return;
    event.preventDefault();
    const [only, more] = shown();
    if (!only || more) return;
    only.radio.checked = true;
    only.radio.focus(); // and Enter there adds
  });
  find();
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
