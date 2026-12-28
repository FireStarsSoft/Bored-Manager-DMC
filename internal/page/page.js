'use strict';
(() => {
  const $ = (id) => document.getElementById(id);
  const code = $('code'), address = $('address'), check = $('check'), connect = $('connect'), out = $('out');
  const secret = $('secret').value;
  const SHAPES = { ok: 'M3.5 8.5l3 3 6-7', fail: 'M4 4l8 8M12 4l-8 8', none: 'M4 8h8' };
  let turn = 0, stop = null, busy = '', ended = false;

  const make = (name, text, kind) => {
    const e = document.createElement(name);
    if (text) e.textContent = text;
    if (kind) e.className = kind;
    return e;
  };
  const draw = (state, label) => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    for (const [k, v] of Object.entries({ width: 16, height: 16, viewBox: '0 0 16 16', role: 'img', 'aria-label': label })) svg.setAttribute(k, v);
    const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    for (const [k, v] of Object.entries({ d: SHAPES[state] || SHAPES.none, class: state, fill: 'none', 'stroke-width': 2, 'stroke-linecap': 'round', 'stroke-linejoin': 'round' })) path.setAttribute(k, v);
    svg.append(path);
    return svg;
  };

  // The buttons keep the focus while they do nothing: whoever uses the keyboard would lose his place.
  const work = (what) => {
    busy = what;
    for (const b of [check, connect]) b.setAttribute('aria-disabled', String(what !== ''));
    code.readOnly = address.readOnly = what === 'connect';
  };
  const opens = (label) => {
    connect.disabled = !label;
    connect.textContent = label || 'Connect';
    connect.classList.toggle('main', Boolean(label));
    check.classList.toggle('main', !label);
  };

  // Nothing of what was typed stays.
  const finish = (text, kind) => {
    ended = true;
    turn++;
    code.value = address.value = '';
    $('form').remove();
    $('buttons').remove();
    const p = make('p', text, kind);
    p.tabIndex = -1;
    out.replaceChildren(p);
    p.focus();
  };

  const show = (r) => {
    if (r.done) return finish(r.done, 'done');
    if (r.over) return finish(r.error, 'advice');
    out.replaceChildren();
    if (r.steps) {
      const list = make('ul');
      for (const s of r.steps) {
        const line = make('li');
        line.append(draw(s.state, s.mark), make('b', s.name), make('span', s.text));
        list.append(line);
      }
      out.append(list);
      check.textContent = 'Check Again';
    }
    for (const n of r.notes || []) {
      const p = make('p', n.text, n.kind);
      if (n.code) p.append(make('code', n.code), n.after || '');
      out.append(p);
    }
    if (r.error) out.append(make('p', r.error, 'advice'));
    if (!r.connect && document.activeElement === connect) check.focus(); // a closed button loses the focus
    opens(r.connect);
  };

  const ask = async (what, text) => {
    if (stop) stop.abort();
    const mine = ++turn;
    stop = new AbortController();
    out.replaceChildren(make('p', text));
    work(what);
    let r;
    try {
      const answer = await fetch('/' + what, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, credentials: 'omit', cache: 'no-store', redirect: 'error', signal: stop.signal,
        body: JSON.stringify({ secret, code: code.value, address: address.value }),
      });
      r = await answer.json();
    } catch {
      r = { over: true, error: what === 'connect' ? 'The icon does not answer any more. Its menu says whether this computer is connected.' : 'This page is over. Open it again from the menu of the icon.' };
    }
    if (mine !== turn) return;
    work('');
    show(r);
  };

  // The address stands in the code, before 52 bytes of which the length is fixed.
  const addressIn = (text) => {
    try {
      const found = atob(text.slice(text.indexOf('.') + 1).replace(/-/g, '+').replace(/_/g, '/')).slice(0, -52);
      return /^[\w.:[\]-]+$/.test(found) ? found : '';
    } catch {
      return '';
    }
  };

  const typed = () => code.value + '\n' + address.value;
  let before = typed();
  const changed = () => {
    if (typed() === before) return; // a line end that is gone again is no change
    before = typed();
    for (const id of ['code-hint', 'address-hint']) $(id).hidden = code.value !== '';
    turn++;
    if (stop) stop.abort();
    work('');
    opens('');
    check.textContent = 'Check';
    out.replaceChildren();
  };
  code.addEventListener('input', () => {
    const found = /dmc-join-[0-9]+\.[\w-]+/.exec(code.value);
    if (found) {
      if (code.value !== found[0]) code.value = found[0]; // the rest of a line is of no use here
      address.value = addressIn(found[0]) || address.value;
    }
    changed();
  });
  code.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return;
    e.preventDefault(); // a code has one line
    $('form').requestSubmit();
  });
  address.addEventListener('input', changed);
  $('form').addEventListener('submit', (e) => {
    e.preventDefault();
    if (!busy) ask('check', 'Checking. This takes some seconds.');
  });
  connect.addEventListener('click', () => {
    if (!busy && !connect.disabled) ask('connect', 'Connecting. This may take a minute.');
  });
  window.addEventListener('pagehide', () => { code.value = ''; });
  setTimeout(() => {
    if (!ended && busy !== 'connect') finish('This page is over. Open it again from the menu of the icon.', 'advice');
  }, Number(document.querySelector('main').dataset.life) * 1000);
})();
