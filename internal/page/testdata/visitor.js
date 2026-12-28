// It stands behind the script of the page, and does what somebody at the page does. What is not as it has to be goes to the test.
(async () => {
  const wrong = [];
  const is = (what, got, want) => { if (got !== want) wrong.push(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`); };
  const $ = (id) => document.getElementById(id);
  const code = $('code'), address = $('address'), check = $('check'), connect = $('connect'), out = $('out');
  const rest = (ms) => new Promise((r) => setTimeout(r, ms));
  const until = async (what, done) => {
    for (let n = 0; n < 500; n++, await rest(20)) if (done()) return;
    throw new Error(`after 10 s: not ${what}; the page says: ${document.body.innerText}`);
  };
  const type = (field, text, all) => { // as a keyboard does it, with the events of the browser
    field.focus();
    if (all) field.select();
    document.execCommand('insertText', false, text);
  };
  const enter = () => {
    const e = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true });
    code.focus();
    code.dispatchEvent(e);
    is('the line end of Enter is kept away', e.defaultPrevented, true);
  };
  const closed = (what) => {
    is(what + ': Connect is closed', connect.disabled, true);
    is(what + ': its words', connect.textContent, 'Connect');
    is(what + ': what stands below', out.textContent, '');
    is(what + ': Check is free', check.getAttribute('aria-disabled') !== 'true', true);
  };
  const open = () => until('open', () => !connect.disabled && check.getAttribute('aria-disabled') === 'false');

  try {
    const { line, only, at } = await (await fetch('/line')).json();
    closed('at the start');
    type(code, line);
    is('what stays of a line', code.value, only);
    is('the address of the code', address.value, at);
    is('the hint', $('code-hint').hidden, true);
    closed('before a check');

    enter();
    await open();
    is('the button', connect.textContent, 'Connect as win-2');
    is('the steps', out.querySelectorAll('li').length, 1);
    is('a step', out.querySelector('li').textContent, 'Port7443 answers in 2 ms');
    code.setSelectionRange(only.length, only.length);
    type(code, '\n');
    is('a line end behind the code', code.value, only);
    is('it closes Connect', connect.disabled, false);
    is('the steps are still there', out.querySelectorAll('li').length, 1);

    type(address, 'x');
    closed('another address');
    type(code, line, true);
    is('the address comes back', address.value, at);

    check.click(); // this one has no end
    is('meanwhile', check.getAttribute('aria-disabled'), 'true');
    await rest(200);
    type(address, 'x');
    closed('a change during a check');
    type(code, line, true);

    check.click();
    await open();
    connect.focus();
    connect.click(); // this one fails
    await until('told', () => out.textContent.includes('It is away'));
    await rest(200);
    is('Connect is closed after it', connect.disabled, true);
    is('the focus', document.activeElement.id, 'check');

    check.click();
    await open();
    connect.focus();
    connect.click();
    await until('at its end', () => !$('form'));
    is('the last words', out.textContent, 'Connected as win-2.');
    is('the focus at the end', document.activeElement === out.firstChild, true);
    is('the buttons', $('buttons'), null);
    is('the fields', code.value + address.value, '');
    is('the code is still somewhere', document.documentElement.outerHTML.includes(only.slice(20)) || document.title.includes(only) || location.href.includes(only), false);
  } catch (e) {
    wrong.push(String(e));
  }
  await fetch('/said', { method: 'POST', body: JSON.stringify(wrong) });
})();
