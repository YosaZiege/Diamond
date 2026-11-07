/* Diamond study app — vanilla JS SPA. */
(function () {
  'use strict';

  const state = { sets: [], olderSets: [], areas: [], currentId: null, set: null, decks: [], noteDirty: false, areaMode: '' };

  // ---- utils ----
  const $ = (sel) => document.querySelector(sel);
  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) =>
    ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  async function api(method, path, body) {
    const opts = { method, headers: { 'Content-Type': 'application/json' } };
    if (body !== undefined) opts.body = JSON.stringify(body);
    const res = await fetch(path, opts);
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch (e) { data = { error: text }; }
    if (!res.ok) throw new Error(data.error || (res.status + ' ' + res.statusText));
    return data;
  }

  let toastTimer;
  function toast(msg) {
    const t = $('#toast');
    t.textContent = msg;
    t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, 2600);
  }

  function openModal(html) {
    $('#modal-box').innerHTML = html;
    $('#modal').hidden = false;
  }
  function closeModal() { $('#modal').hidden = true; $('#modal-box').innerHTML = ''; }
  $('#modal').addEventListener('click', (e) => { if (e.target.id === 'modal') closeModal(); });

  // Vault notes are topics. Older Diamond sets remain available for linking.
  async function loadSets() {
    const [topics, areas] = await Promise.all([api('GET', '/api/topics'), api('GET', '/api/areas')]);
    state.sets = topics.topics || [];
    state.olderSets = topics.older_sets || [];
    state.areas = areas.areas || [];
    renderSets();
  }

  function renderSets() {
    const list = $('#sets-list');
    const query = $('#topic-search').value.toLowerCase().trim();
    const areas = (state.areas || []).filter((a) => !query || a.name.toLowerCase().includes(query));
    list.innerHTML = areas.map((area) => {
      const topics = state.sets.filter((s) => s.area === area.name && (!query || `${s.title} ${s.kind}`.toLowerCase().includes(query)));
      return `
        <div class="sidebar-title" style="margin-top:14px">${esc(area.name)}</div>
        <button class="btn small ${state.areaMode === area.name ? 'primary' : ''}" data-area="${esc(area.name)}" style="width:100%;text-align:left;margin-bottom:6px">Practice all ${esc(area.name)}</button>
        ${topics.map((s) => `<div class="set-item ${s.id === state.currentId ? 'active' : ''}" data-id="${s.id}"><span class="name">${esc(s.title)}</span></div>`).join('')}
      `;
    }).join('') || '<p class="muted small">No matching areas.</p>';
    list.querySelectorAll('.set-item').forEach((el) => {
      el.addEventListener('click', () => selectSet(el.dataset.id));
    });
    list.querySelectorAll('[data-area]').forEach((el) => el.addEventListener('click', () => selectArea(el.dataset.area)));
  }

  async function selectArea(area) {
    if (state.noteDirty && !confirm('Unsaved Obsidian note changes. Leave without saving?')) return;
    state.noteDirty = false;
    try {
      const data = await api('GET', '/api/areas/' + encodeURIComponent(area) + '/cards');
      state.areaMode = area;
      state.currentId = 'area:' + area;
      state.set = { set: { name: area }, cards: data.cards || [], stats: { total: data.total }, goal: data.goal || '' };
      renderSets();
      $('#empty-state').hidden = true;
      $('#set-panel').hidden = false;
      $('#set-name').textContent = area + ' — entire area';
      $('#set-stats').innerHTML = `<div class="stat"><b>${data.total}</b>cards</div>`;
      document.querySelectorAll('#tabs button').forEach((b) => { b.hidden = b.dataset.tab !== 'cards'; });
      switchTab('cards');
    } catch (e) { toast(e.message); }
  }

  async function selectSet(id) {
    if (state.noteDirty && !confirm('Unsaved Obsidian note changes. Reload without saving?')) return;
    state.noteDirty = false;
    state.currentId = id;
    const isTopic = state.sets.some((t) => t.id === id);
    const [data, vault] = await Promise.all([api('GET', isTopic ? '/api/topics/' + id : '/api/sets/' + id), api('GET', '/api/vault/decks')]);
    state.decks = vault.decks || [];
    state.areaMode = '';
    state.set = data;
    document.querySelectorAll('#tabs button').forEach((b) => { b.hidden = false; });
    renderSets();
    $('#empty-state').hidden = true;
    $('#set-panel').hidden = false;
    $('#set-name').textContent = isTopic ? state.sets.find((t) => t.id === id)?.area + ' / ' + state.sets.find((t) => t.id === id)?.title : data.set.name;
    $('#set-stats').innerHTML = `
      <div class="stat"><b>${data.stats.total}</b>cards</div>`;
    switchTab(data.vault_note ? 'notes' : 'study');
    renderStudy();
  }

  $('#topic-search').addEventListener('input', renderSets);

  function switchTab(name) {
    if (state.noteDirty && name !== 'notes') {
      if (!confirm('Unsaved Obsidian note changes. Leave without saving?')) return;
      state.noteDirty = false;
    }
    document.querySelectorAll('#tabs button').forEach((b) => b.classList.toggle('active', b.dataset.tab === name));
    ['study', 'cards', 'notes', 'quiz', 'tutor'].forEach((t) => {
      $('#pane-' + t).hidden = t !== name;
    });
    if (name === 'cards') renderCards();
    if (name === 'notes') renderNotes();
    if (name === 'quiz') renderQuiz();
    if (name === 'tutor') renderTutor();
  }
  $('#tabs').addEventListener('click', (e) => {
    const btn = e.target.closest('button[data-tab]');
    if (btn) switchTab(btn.dataset.tab);
  });

  // ---- study pane ----
  function deckOptions() {
    const area = state.set.vault_note?.path?.split('/')[1] || state.set.set.name;
    return state.decks.map((d, i) => `<option value="${i}" ${d.area === area ? 'selected' : ''}>${esc(d.area)} / ${esc(d.file)}</option>`).join('');
  }

  function renderStudy() {
    const d = state.set;
    const topic = !!d.vault_note;
    const sources = (d.sources || []).map((s) => `
      <div class="card">
        <div class="row">
          <h3 style="margin:0">${esc(s.title)}</h3>
          <span class="badge">${esc(s.kind)}</span>
          ${s.next_rune ? `<span class="badge">${s.next_rune} chars studied</span>` : ''}
          <span style="flex:1"></span>
          <button class="btn small" data-gen-source="${s.id}">Generate from this source</button>
          <button class="btn small danger" data-del-source="${s.id}">unlink</button>
        </div>
        <p class="muted small" style="max-height:70px;overflow:hidden">${esc(s.preview || '')}</p>
        ${s.resource_path ? `<p class="muted small">${esc(s.resource_path)} · <a href="/api/sources/${s.id}/file">Download original</a></p>` : ''}
      </div>`).join('');
    const rootFiles = (d.resource_files || []).map((f) => `
      <div class="row" style="margin-bottom:6px"><span class="badge ${f.linked ? 'green' : ''}">${f.linked ? 'Indexed' : 'Available'}</span>
        <span class="small">${esc(f.name)}</span><span style="flex:1"></span>
        ${!f.linked ? `<button class="btn small" data-index-file="${esc(f.name)}">Index for flashcards</button>` : ''}</div>`).join('');

    $('#pane-study').innerHTML = `
      <div class="panel-grid">
        <div>
          <div class="card">
            <h3>${topic ? 'Resources for this title' : 'Add material'}</h3>
            ${topic ? `<p class="muted small">Shared vault-root directory: <code>${esc(d.resource_dir || '')}</code><br>Files for this title start with <code>${esc(state.sets.find((t) => t.id === state.currentId)?.title || '')} -- </code></p>` : ''}
            <div class="field">
              <label>Title</label>
              <input type="text" id="src-title" placeholder="e.g. Go channels lecture" />
            </div>
            <div class="field">
              <label>Paste reference text / markdown</label>
              <textarea id="src-content" placeholder="Paste your notes, lecture text, or article here…"></textarea>
            </div>
            <div class="row">
              <button class="btn primary" id="add-source-btn">Add source</button>
              <button class="btn" id="upload-btn">Upload files</button>
              <input type="file" id="file-input" accept=".pdf,.txt,.md,.markdown" multiple hidden />
            </div>
            <div class="field"><label><input type="checkbox" id="force-ocr" /> Force OCR for PDFs with a poor text layer (English + French)</label></div>
            <p class="muted small">Upload up to 12 files per batch. Scanned PDFs use OCR automatically (up to 50 pages).</p>
          </div>
          <div class="card">
            <h3>Practice ${topic ? 'this Obsidian note and its resources' : 'this material'}</h3>
            <div class="row">
              <button class="btn primary" id="gen-cards-btn">Generate useful flashcards</button>
              ${topic ? '<button class="btn" id="note-open-btn">Edit Obsidian note</button><button class="btn" data-gen-source="vault-note">Generate from note</button>' : '<button class="btn" id="gen-note-btn">Study note</button>'}
              <button class="btn" id="gen-quiz-btn">Quiz</button>
            </div>
            <p class="muted small mt">Diamond chooses how many source-backed cards are worth keeping. It may create none.</p>
          </div>
          <div class="card">
            <h3>Practice your existing Anki cards</h3>
            <div class="field"><label>Existing vault deck</label><select id="import-deck">${deckOptions()}</select></div>
            <div class="field"><label><input type="checkbox" id="vault-as-source" /> Also use its cards as material for new questions</label></div>
            <button class="btn" id="import-anki-btn" ${state.decks.length ? '' : 'disabled'}>Import cards into this set</button>
            <p class="muted small">Copies cards for short-term practice. Your vault and Anki review history stay intact.</p>
          </div>
          ${topic && state.olderSets.length ? `<div class="card"><h3>Older Diamond work</h3>
            <p class="muted small">Attach an older set to this vault note without losing its cards.</p>
            <select id="legacy-picker">${state.olderSets.map((s) => `<option value="${esc(s.id)}">${esc(s.name)}</option>`).join('')}</select>
            <button class="btn mt" id="legacy-link-btn">Link older set</button></div>` : ''}
        </div>
        <div>
          <h3 style="margin-top:0">${topic ? 'Indexed resources' : 'Sources'}</h3>
          <div id="sources-list">${sources || '<p class="muted small">No material yet.</p>'}</div>
          ${topic ? `<div class="card"><h3>Files in ${esc(d.resource_dir || '')}</h3>
            ${rootFiles || '<p class="muted small">No files for this title yet. Upload above or put a file in the folder with the title prefix.</p>'}</div>` : ''}
        </div>
      </div>`;

    $('#add-source-btn').addEventListener('click', addSource);
    $('#gen-cards-btn').addEventListener('click', genCards);
    if (topic) {
      $('#note-open-btn').onclick = () => switchTab('notes');
      if ($('#legacy-link-btn')) $('#legacy-link-btn').onclick = linkOlderSet;
    } else $('#gen-note-btn').addEventListener('click', genNote);
    $('#gen-quiz-btn').addEventListener('click', genQuiz);
    $('#import-anki-btn').addEventListener('click', importAnki);
    $('#upload-btn').addEventListener('click', () => $('#file-input').click());
    $('#file-input').addEventListener('change', uploadFile);
    document.querySelectorAll('[data-del-source]').forEach((b) =>
      b.addEventListener('click', () => delSource(b.dataset.delSource)));
    document.querySelectorAll('[data-gen-source]').forEach((b) =>
      b.addEventListener('click', () => genCards(b.dataset.genSource)));
    document.querySelectorAll('[data-index-file]').forEach((b) =>
      b.addEventListener('click', () => indexResource(b.dataset.indexFile)));
  }

  async function indexResource(name) {
    const btn = [...document.querySelectorAll('[data-index-file]')].find((b) => b.dataset.indexFile === name);
    btn.disabled = true;
    try {
      await api('POST', '/api/topics/' + encodeURIComponent(state.currentId) + '/resources/index',
        { name, ocr: $('#force-ocr')?.checked || false });
      toast('Resource indexed for flashcards');
      await selectSet(state.currentId);
      switchTab('study');
    } catch (e) { toast(e.message); btn.disabled = false; }
  }

  async function addSource() {
    const title = $('#src-title').value.trim() || 'Untitled';
    const content = $('#src-content').value;
    if (!content.trim()) return toast('Paste some content first');
    try {
      await api('POST', '/api/sources', { set_id: state.currentId, kind: 'text', title, content });
      $('#src-title').value = ''; $('#src-content').value = '';
      toast('Source added');
      await selectSet(state.currentId);
    } catch (e) { toast(e.message); }
  }

  async function uploadFile() {
    const files = Array.from($('#file-input').files);
    if (!files.length) return;
    await uploadFiles(files, state.currentId, $('#upload-btn'));
    $('#file-input').value = '';
  }

  async function uploadFiles(files, setId, btn) {
    if (btn) { btn.disabled = true; btn.innerHTML = '<span class="spinner"></span>Extracting…'; }
    const fd = new FormData();
    fd.append('set_id', setId);
    if ($('#force-ocr')?.checked) fd.append('ocr','true');
    files.forEach((file) => fd.append('files', file));
    try {
      const res = await fetch('/api/sources/uploads', { method: 'POST', body: fd });
      const text = await res.text();
      let data = {};
      try { data = JSON.parse(text); } catch (e) { data = { error: text }; }
      if (!res.ok) throw new Error(data.error || 'upload failed');
      toast('Added ' + data.added.length + ' files');
      await selectSet(setId);
    } catch (e) { toast(e.message); throw e; }
    finally { if (btn && btn.isConnected) { btn.disabled = false; btn.textContent = 'Upload files'; } }
  }

  async function linkOlderSet() {
    const oldId = $('#legacy-picker').value;
    if (!oldId || !confirm('Link this older set to the current vault note?')) return;
    const topic = state.sets.find((t) => t.id === state.currentId);
    try {
      const r = await api('POST','/api/topics/' + topic.id + '/link',{ set_id:oldId });
      await loadSets(); await selectSet(r.set_id);
      toast('Older cards and resources linked to this Obsidian topic');
    } catch (e) { toast(e.message); }
  }

  async function importAnki() {
    const deck = state.decks[+$('#import-deck').value];
    if (!deck) return toast('Choose a vault deck');
    try {
      const result = await api('POST', '/api/vault/import', { set_id: state.currentId, area: deck.area, file: deck.file, as_source: $('#vault-as-source').checked });
      toast('Imported ' + result.imported + ' cards' + (result.added_source ? ' and their source text' : '') + ' (duplicates skipped)');
      await selectSet(state.currentId);
      switchTab('cards');
    } catch (e) { toast(e.message); }
  }

  async function delSource(id) {
    if (!confirm('Unlink this resource from Diamond? The original file remains in your vault.')) return;
    await api('DELETE', '/api/sources/' + id);
    await selectSet(state.currentId);
  }

  async function genCards(sourceId) {
    // Event listeners pass a MouseEvent; only explicit string IDs select a source.
    if (typeof sourceId !== 'string') sourceId = '';
    const btn = sourceId ? document.querySelector(`[data-gen-source="${sourceId}"]`) : $('#gen-cards-btn');
    btn.disabled = true; btn.innerHTML = '<span class="spinner"></span>Generating…';
    try {
      const data = await api('POST', '/api/generate/flashcards', { set_id: state.currentId, source_id: sourceId });
      toast('Created ' + data.created + ' grounded cards; filtered ' + data.rejected + (data.limited ? '. Some material was not covered.' : ''));
      await selectSet(state.currentId);
      switchTab('cards');
    } catch (e) { toast(e.message); }
    finally { if (btn.isConnected) { btn.disabled = false; btn.textContent = sourceId ? 'Generate from this source' : 'Generate useful flashcards'; } }
  }

  async function genNote() {
    const btn = $('#gen-note-btn');
    btn.disabled = true; btn.innerHTML = '<span class="spinner"></span>…';
    try {
      await api('POST', '/api/generate/notes', { set_id: state.currentId });
      toast('Note created');
      await selectSet(state.currentId);
    } catch (e) { toast(e.message); }
    finally { btn.disabled = false; btn.textContent = 'Study note'; }
  }

  function genQuiz() { switchTab('quiz'); renderQuiz(true); }

  // ---- cards pane ----
  function renderCards() {
    const cards = state.set.cards || [];
    if (state.areaMode) {
      $('#pane-cards').innerHTML = `
        <div class="card"><h3>Area goal</h3>
          <p class="muted small">Frames every generated card and answer around this goal (e.g. prepare me for a jury defence).</p>
          <textarea id="area-goal" style="min-height:60px" placeholder="e.g. Prepare me to defend this project in front of a jury…">${esc(state.set.goal || '')}</textarea>
          <div class="row mt"><button class="btn" id="save-goal-btn">Save goal</button></div>
        </div>
        <div class="card"><h3>All ${esc(state.areaMode)} flashcards</h3>
          <p class="muted small">Combines cards from every topic in this area and its existing Anki deck. Done/Again resets whenever you open this area.</p>
          <div class="row"><button class="btn primary" id="review-btn">Practice all (${cards.length})</button>
            <button class="btn" id="generate-area-btn">Generate ${esc(state.areaMode)} flashcards</button>
            <button class="btn danger" id="regenerate-btn">Regenerate all</button>
            <button class="btn" id="add-questions-btn">Add questions</button></div>
          <p class="muted small" id="area-generate-status">Pulls from the whole ${esc(state.areaMode)} directory — every note, resource, and raw inbox file.</p></div>
        ${cards.map((c) => `<div class="card flashcard"><span class="badge">${esc(c.topic)}</span>
          <div class="front">${esc(c.front)}</div><div class="back">${esc(c.back)}</div></div>`).join('') || '<p class="muted">No cards yet. Generate from the area, add questions, or import its Anki deck.</p>'}`;
      $('#review-btn').onclick = startReview;
      $('#generate-area-btn').onclick = generateArea;
      $('#regenerate-btn').onclick = regenerateArea;
      $('#add-questions-btn').onclick = () => promptQuestions(state.areaMode);
      $('#save-goal-btn').onclick = async () => {
        const goal = $('#area-goal').value.trim();
        try {
          await api('PUT', '/api/areas/' + encodeURIComponent(state.areaMode) + '/goal', { goal });
          state.set.goal = goal;
          toast('Goal saved for ' + state.areaMode);
        } catch (e) { toast(e.message); }
      };
      return;
    }
    const rows = cards.map((c) => `
      <div class="card flashcard" data-id="${c.id}">
        <div class="front">${esc(c.front)}</div>
        <div class="back">${esc(c.back)}</div>
        ${c.evidence ? `<p class="muted small">Source quote: “${esc(c.evidence)}”</p>` : ''}
        ${c.feedback ? `<p class="badge yellow">Flagged: ${esc(c.feedback)}</p>` : ''}
        <div class="meta">
          <div>
            ${(c.tags || []).map((t) => `<span class="badge accent">${esc(t)}</span>`).join(' ')}
            ${c.anki_file ? `<span class="badge green">Anki ${c.sync_needed ? '· update pending' : '· synced'}</span>` : ''}
          </div>
          <div>
            <button class="btn small" data-feedback="${c.id}">Flag / improve</button>
            <button class="btn small" data-edit="${c.id}">edit</button>
            <button class="btn small" data-export="${c.id}">${c.anki_file ? 'Sync to Anki' : 'Send to Anki'}</button>
            <button class="btn small danger" data-del="${c.id}">remove</button>
          </div>
        </div>
      </div>`).join('');

    $('#pane-cards').innerHTML = `
      <div class="row" style="margin-bottom:16px">
        <button class="btn primary" id="review-btn">Practice (${cards.length})</button>
        <button class="btn" id="add-card-btn">+ Add card</button>
        <select id="export-deck" style="max-width:260px" aria-label="Anki destination deck">${deckOptions()}</select>
      </div>
      <div id="cards-list">${rows || '<p class="muted">No cards yet. Generate or add one.</p>'}</div>`;

    $('#review-btn').addEventListener('click', () => startReview());
    $('#add-card-btn').addEventListener('click', () => openCardForm());
    document.querySelectorAll('[data-del]').forEach((b) => b.addEventListener('click', () => delCard(b.dataset.del)));
    document.querySelectorAll('[data-edit]').forEach((b) => b.addEventListener('click', () => openCardForm(b.dataset.edit)));
    document.querySelectorAll('[data-feedback]').forEach((b) => b.addEventListener('click', () => flagCard(b.dataset.feedback)));
    document.querySelectorAll('[data-export]').forEach((b) => b.addEventListener('click', () => exportCard(b.dataset.export)));
  }

  async function generateArea() {
    const area = state.areaMode;
    if (!area || !confirm(`Generate flashcards from the whole ${area} directory (every note + resource)?`)) return;
    const btn = $('#generate-area-btn'); btn.disabled = true;
    try {
      const result = await api('POST', '/api/areas/' + encodeURIComponent(area) + '/generate', {});
      toast('Created ' + result.created + ' ' + area + ' flashcards; filtered ' + result.rejected);
      await selectArea(area);
    } catch (e) { toast(e.message); }
    finally { if (btn.isConnected) btn.disabled = false; }
  }

  async function regenerateArea() {
    const area = state.areaMode;
    if (!area || !confirm(`Delete ${area}'s generated flashcards and regenerate them from the current notes, resources, and goal?`)) return;
    const btn = $('#regenerate-btn'); btn.disabled = true;
    try {
      const result = await api('POST', '/api/areas/' + encodeURIComponent(area) + '/regenerate', {});
      toast('Cleared ' + result.cleared + ', created ' + result.created + ' ' + area + ' flashcards');
      await selectArea(area);
    } catch (e) { toast(e.message); }
    finally { if (btn.isConnected) btn.disabled = false; }
  }

  function promptQuestions(area) {
    const datalist = state.areas.map((a) => `<option value="${esc(a.name)}">`).join('');
    openModal(`<h2>Add flashcards from questions</h2>
      <div class="field"><label>Area</label>
        <input type="text" id="q-area" list="area-list" value="${esc(area || '')}" placeholder="e.g. System design" />
        <datalist id="area-list">${datalist}</datalist></div>
      <div class="field"><label>Questions (one per line, or paste a numbered list)</label>
        <textarea id="q-text" style="min-height:180px" placeholder="What happens between tapping Login and seeing your dashboard?"></textarea></div>
      <div class="row"><button class="btn primary" id="q-submit">Generate flashcards</button>
      <button class="btn" id="q-cancel">Cancel</button></div>`);
    $('#q-cancel').onclick = closeModal;
    $('#q-submit').onclick = async () => {
      const areaName = $('#q-area').value.trim();
      const text = $('#q-text').value;
      if (!areaName || !text.trim()) return toast('Area and questions required');
      const btn = $('#q-submit'); btn.disabled = true; btn.textContent = 'Generating…';
      try {
        const result = await api('POST', '/api/questions', { area: areaName, text });
        closeModal();
        await loadSets();
        await selectArea(areaName);
        toast('Created ' + result.created + ' flashcards for ' + areaName);
      } catch (e) { toast(e.message); if (btn.isConnected) { btn.disabled = false; btn.textContent = 'Generate flashcards'; } }
    };
    setTimeout(() => { const t = $('#q-area'); if (t && !t.value) t.focus(); }, 50);
  }

  async function exportCard(id) {
    const card = state.set.cards.find((c) => c.id === id);
    const deck = state.decks[+$('#export-deck').value];
    if (!card.anki_file && !deck) return toast('Choose an existing vault deck first');
    if (!card.anki_file && !confirm('Add this card to ' + deck.area + ' in your Obsidian/Anki vault?')) return;
    if (card.anki_file && !card.sync_needed) return toast('Already synced with Anki');
    try {
      const result = await api('POST', '/api/cards/' + id + '/export', { area: deck ? deck.area : '', file: deck ? deck.file : '' });
      toast('Synced to ' + result.path);
      await selectSet(state.currentId); switchTab('cards');
    } catch (e) { toast(e.message); }
  }

  function flagCard(id, onDone) {
    const card = state.set.cards.find((c) => c.id === id);
    openModal(`<h2>Improve this card</h2><p class="muted">${esc(card.front)}</p>
      <div class="field"><label>What is wrong or missing?</label><textarea id="card-reason" placeholder="e.g. too broad, answer is not in my notes, needs an example…">${esc(card.feedback || '')}</textarea></div>
      <div class="row"><button class="btn primary" id="revise-now">Ask Diamond to revise</button>
      <button class="btn" id="flag-only">Save feedback</button><button class="btn" id="flag-cancel">Cancel</button></div>`);
    $('#flag-cancel').onclick = closeModal;
    async function save(revise) {
      const reason = $('#card-reason').value.trim();
      if (!reason) return toast('Describe what needs fixing');
      const btn = revise ? $('#revise-now') : $('#flag-only');
      btn.disabled = true;
      try {
        await api('POST', '/api/cards/' + id + '/feedback', { reason });
        if (revise) {
          btn.textContent = 'Revising…';
          await api('POST', '/api/cards/' + id + '/revise', {});
        }
        closeModal();
        if (onDone) {
          state.set = await api('GET', '/api/sets/' + state.currentId);
          await onDone();
        } else {
          await selectSet(state.currentId); switchTab('cards');
        }
        toast(revise ? 'Card revised; sync to Anki if linked' : 'Feedback saved');
      } catch (e) { toast(e.message); btn.disabled = false; btn.textContent = revise ? 'Ask Diamond to revise' : 'Save feedback'; }
    }
    $('#flag-only').onclick = () => save(false);
    $('#revise-now').onclick = () => save(true);
  }

  function openCardForm(cardId) {
    const c = cardId ? (state.set.cards || []).find((x) => x.id === cardId) : null;
    const tags = c ? (c.tags || []).join(', ') : '';
    openModal(`
      <h2>${c ? 'Edit card' : 'New card'}</h2>
      <div class="field"><label>Front</label><textarea id="f-front">${esc(c ? c.front : '')}</textarea></div>
      <div class="field"><label>Back</label><textarea id="f-back">${esc(c ? c.back : '')}</textarea></div>
      <div class="field"><label>Tags (comma-separated)</label><input type="text" id="f-tags" value="${esc(tags)}" /></div>
      <div class="row">
        <button class="btn primary" id="f-save">Save</button>
        <button class="btn" id="f-cancel">Cancel</button>
      </div>`);
    $('#f-cancel').addEventListener('click', closeModal);
    $('#f-save').addEventListener('click', async () => {
      const front = $('#f-front').value;
      const back = $('#f-back').value;
      const tagList = $('#f-tags').value.split(',').map((s) => s.trim()).filter(Boolean);
      if (!front.trim()) return toast('Front is required');
      try {
        if (c) await api('PATCH', '/api/cards/' + c.id, { front, back, tags: tagList });
        else await api('POST', '/api/cards', { set_id: state.currentId, front, back, tags: tagList });
        closeModal();
        await selectSet(state.currentId);
        switchTab('cards');
      } catch (e) { toast(e.message); }
    });
  }

  async function delCard(id) {
    if (!confirm('Remove this card?')) return;
    await api('DELETE', '/api/cards/' + id);
    await selectSet(state.currentId);
    switchTab('cards');
  }

  function startReview() {
    const all = state.set.cards || [];
    if (!all.length) return toast('No cards in this set yet');

    const queue = [...all];
    let done = 0;

    function cardHTML(c) {
      return `
        <div class="review-card" id="rv-card">
          <div class="prompt">${state.areaMode ? esc(c.topic) : 'front'}</div>
          <div id="rv-front">${esc(c.front)}</div>
          <div class="answer" id="rv-answer" hidden>${esc(c.back)}</div>
        </div>
        <div class="grade-row" id="rv-grades" hidden>
          <button class="btn again" data-a="again">Again</button>
          <button class="btn good" data-a="done">Done</button>
        </div>
        <button class="btn small danger" id="rv-remove" style="display:block;margin:12px auto 0">${state.areaMode ? 'Skip this session' : 'Remove this card'}</button>`;
    }

    function finish() {
      $('#pane-cards').innerHTML = `
        <div class="review-stage">
          <div class="card" style="text-align:center">
            <h3>Session complete</h3>
            <p class="muted">Cleared ${done} card${done === 1 ? '' : 's'}.</p>
            <button class="btn primary" id="again-btn">Practice again</button>
            <button class="btn" id="finish-btn">Back to cards</button>
          </div>
        </div>`;
      $('#again-btn').addEventListener('click', startReview);
      $('#finish-btn').addEventListener('click', () => switchTab('cards'));
      toast('All done');
    }

    function render() {
      if (!queue.length) return finish();
      const c = queue[0];
      $('#pane-cards').innerHTML = `
        <div class="review-stage">
          <div class="muted small" style="margin-bottom:8px">
            Remaining: ${queue.length} · Cleared: ${done}
          </div>
          ${cardHTML(c)}
        </div>`;
      let revealed = false;
      $('#rv-card').addEventListener('click', () => {
        if (revealed) return;
        revealed = true;
        $('#rv-answer').hidden = false;
        $('#rv-grades').hidden = false;
      });
      $('#rv-grades').querySelectorAll('button').forEach((b) =>
        b.addEventListener('click', () => {
          queue.shift();
          if (b.dataset.a === 'again') {
            queue.push(c); // back of the queue to see it again
          } else {
            done++;
          }
          render();
        }));
      $('#rv-remove').addEventListener('click', async () => {
        if (state.areaMode) { queue.shift(); render(); return; }
        if (!confirm('Remove this card? It will be deleted.')) return;
        await api('DELETE', '/api/cards/' + c.id);
        queue.shift();
        render();
      });
      if (!state.areaMode) {
        const flag = document.createElement('button');
        flag.className = 'btn small'; flag.textContent = 'Flag / improve this card';
        $('#rv-remove').before(flag);
        flag.onclick = () => flagCard(c.id, async () => {
          const revised = state.set.cards.find((x) => x.id === c.id);
          if (revised) Object.assign(c, revised);
          render();
        });
      }
    }

    render();
  }

  // ---- notes pane ----
  function renderNotes() {
    if (state.set.vault_note) {
      const note = state.set.vault_note;
      $('#pane-notes').innerHTML = `<div class="card">
        <div class="row"><h3 style="margin:0">Obsidian note</h3><span class="badge">${esc(note.path)}</span></div>
        <p class="muted small">Edit the body here or in Obsidian/Neovim. Frontmatter is preserved. Conflicting edits will not be overwritten.</p>
        <textarea id="vault-note-editor" spellcheck="false" style="min-height:460px; font-family:monospace">${esc(note.body)}</textarea>
        <div class="row mt"><button class="btn primary" id="save-vault-note">Save to Obsidian</button>
        <button class="btn" id="reload-vault-note">Reload from vault</button></div>
      </div>`;
      const editor = $('#vault-note-editor');
      editor.oninput = () => { state.noteDirty = true; };
      $('#save-vault-note').onclick = async () => {
        try {
          const result = await api('PUT','/api/topics/'+state.currentId+'/note',{body:editor.value,etag:state.set.vault_note.etag});
          state.set.vault_note.body = result.body;
          state.set.vault_note.etag = result.etag;
          state.noteDirty = false;
          toast('Saved to '+note.path);
        } catch (e) { toast(e.message); }
      };
      $('#reload-vault-note').onclick = () => selectSet(state.currentId);
      return;
    }
    const notes = state.set.notes || [];
    const rows = notes.map((n) => `
      <div class="card" data-note="${n.id}">
        <div class="row">
          <h3 style="margin:0">${esc(n.title || 'Untitled')}</h3>
          <span style="flex:1"></span>
          <button class="btn small" data-edit-note="${n.id}">edit</button>
          <button class="btn small danger" data-del-note="${n.id}">delete</button>
        </div>
        <div class="muted small" style="max-height:120px;overflow:hidden;white-space:pre-wrap">${esc(n.body.slice(0, 500))}</div>
      </div>`).join('');

    $('#pane-notes').innerHTML = `
      <div class="row" style="margin-bottom:16px">
        <button class="btn primary" id="gen-note-btn2">Generate note</button>
        <button class="btn" id="add-note-btn">+ New note</button>
      </div>
      <div id="notes-list">${rows || '<p class="muted">No notes yet.</p>'}</div>`;

    $('#gen-note-btn2').addEventListener('click', async () => {
      const btn = $('#gen-note-btn2');
      btn.disabled = true; btn.innerHTML = '<span class="spinner"></span>…';
      try { await api('POST', '/api/generate/notes', { set_id: state.currentId }); await selectSet(state.currentId); renderNotes(); toast('Note created'); }
      catch (e) { toast(e.message); }
      finally { btn.disabled = false; btn.textContent = 'Generate note'; }
    });
    $('#add-note-btn').addEventListener('click', () => openNoteForm());
    document.querySelectorAll('[data-edit-note]').forEach((b) => b.addEventListener('click', () => openNoteForm(b.dataset.editNote)));
    document.querySelectorAll('[data-del-note]').forEach((b) => b.addEventListener('click', () => delNote(b.dataset.delNote)));
  }

  function openNoteForm(noteId) {
    const n = noteId ? (state.set.notes || []).find((x) => x.id === noteId) : null;
    openModal(`
      <h2>${n ? 'Edit note' : 'New note'}</h2>
      <div class="field"><label>Title</label><input type="text" id="f-title" value="${esc(n ? n.title : '')}" /></div>
      <div class="field"><label>Body (markdown)</label><textarea id="f-body" style="min-height:200px">${esc(n ? n.body : '')}</textarea></div>
      <div class="row">
        <button class="btn primary" id="f-save">Save</button>
        <button class="btn" id="f-cancel">Cancel</button>
      </div>`);
    $('#f-cancel').addEventListener('click', closeModal);
    $('#f-save').addEventListener('click', async () => {
      const title = $('#f-title').value;
      const body = $('#f-body').value;
      try {
        if (n) await api('PATCH', '/api/notes/' + n.id, { title, body });
        else await api('POST', '/api/notes', { set_id: state.currentId, title, body });
        closeModal();
        await selectSet(state.currentId);
        renderNotes();
      } catch (e) { toast(e.message); }
    });
  }

  async function delNote(id) {
    if (!confirm('Delete this note?')) return;
    await api('DELETE', '/api/notes/' + id);
    await selectSet(state.currentId);
    renderNotes();
  }

  // ---- quiz pane ----
  let quizData = [];

  function renderQuiz(auto) {
    if (!auto) {
      $('#pane-quiz').innerHTML = `
        <div class="card">
          <h3>Quiz</h3>
          <p class="muted small">Generate a quiz from this set's material, then answer and check yourself.</p>
          <button class="btn primary" id="quiz-gen-btn">Generate quiz</button>
        </div>
        <div id="quiz-holder"></div>`;
      $('#quiz-gen-btn').addEventListener('click', () => generateQuiz());
      return;
    }
    generateQuiz();
  }

  async function generateQuiz() {
    const btn = $('#quiz-gen-btn');
    if (btn) { btn.disabled = true; btn.innerHTML = '<span class="spinner"></span>Generating…'; }
    try {
      const data = await api('POST', '/api/generate/quiz', { set_id: state.currentId, count: 5 });
      quizData = data.questions || [];
      renderQuizQuestions();
    } catch (e) { toast(e.message); }
    finally { if (btn) { btn.disabled = false; btn.textContent = 'Generate quiz'; } }
  }

  function renderQuizQuestions() {
    const html = quizData.map((q, i) => {
      const opts = (q.options && q.options.length)
        ? `<div class="options">${q.options.map((o) => `<label><input type="radio" name="q${i}" value="${esc(o)}"> ${esc(o)}</label>`).join('')}</div>`
        : `<div class="field"><label>Your answer</label><textarea id="q${i}-open" placeholder="Type your answer…"></textarea></div>`;
      return `<div class="quiz-q" data-i="${i}">
        <strong>${i + 1}. ${esc(q.question)}</strong>
        ${opts}
        <div class="row" style="margin-top:10px"><button class="btn" data-check="${i}">Check</button></div>
        <div class="result hidden" id="q${i}-result"></div>
      </div>`;
    }).join('');
    $('#pane-quiz').innerHTML = `
      <div class="row" style="margin-bottom:14px">
        <button class="btn" id="quiz-regen-btn">↻ Regenerate</button>
        <span class="muted small">${quizData.length} questions</span>
      </div>${html}`;
    $('#quiz-regen-btn').addEventListener('click', generateQuiz);
    document.querySelectorAll('[data-check]').forEach((b) =>
      b.addEventListener('click', () => checkAnswer(+b.dataset.check)));
  }

  async function checkAnswer(i) {
    const q = quizData[i];
    let userAnswer = '';
    const openEl = $('#q' + i + '-open');
    if (openEl) userAnswer = openEl.value;
    else {
      const sel = document.querySelector(`input[name="q${i}"]:checked`);
      if (!sel) return toast('Pick an answer first');
      userAnswer = sel.value;
    }
    const resultEl = $('#q' + i + '-result');
    resultEl.hidden = false;
    resultEl.className = 'result';
    resultEl.textContent = 'Checking…';
    try {
      const r = await api('POST', '/api/quiz/check', { question: q.question, answer: q.answer || '', user_answer: userAnswer });
      resultEl.classList.add(r.correct ? 'correct' : 'wrong');
      resultEl.textContent = (r.correct ? '✓ ' : '✗ ') + (r.feedback || '');
    } catch (e) { resultEl.textContent = e.message; resultEl.classList.add('wrong'); }
  }

  // ---- tutor pane ----
  function renderTutor() {
    if ($('#pane-tutor').dataset.ready) return;
    $('#pane-tutor').dataset.ready = '1';
    $('#pane-tutor').innerHTML = `
      <div class="card" style="max-width:760px;margin:0 auto">
        <h3>Tutor</h3>
        <p class="muted small">Ask about the material in this set. Answers are grounded in your sources where possible.</p>
        <div class="chat-log" id="chat-log"></div>
        <div class="chat-input">
          <input type="text" id="chat-input" placeholder="Ask a question…" />
          <button class="btn primary" id="chat-send">Send</button>
        </div>
      </div>`;
    $('#chat-send').addEventListener('click', sendChat);
    $('#chat-input').addEventListener('keydown', (e) => { if (e.key === 'Enter') sendChat(); });
  }

  async function sendChat() {
    const input = $('#chat-input');
    const msg = input.value.trim();
    if (!msg) return;
    input.value = '';
    const log = $('#chat-log');
    log.insertAdjacentHTML('beforeend', `<div class="msg user">${esc(msg)}</div>`);
    const thinking = document.createElement('div');
    thinking.className = 'msg bot';
    thinking.innerHTML = '<span class="spinner"></span> thinking…';
    log.appendChild(thinking);
    log.scrollTop = log.scrollHeight;
    try {
      const r = await api('POST', '/api/tutor', { set_id: state.currentId, message: msg });
      thinking.textContent = r.response || '(no response)';
    } catch (e) { thinking.textContent = 'Error: ' + e.message; }
    log.scrollTop = log.scrollHeight;
  }

  // ---- new Obsidian note ----
  function promptNewSet() {
    const areas = [...new Set(state.sets.map((s) => s.area))].sort();
    openModal(`
      <h2>New Obsidian topic note</h2>
      <div class="field"><label>Area</label><select id="new-note-area">${areas.map((a) => `<option value="${esc(a)}">${esc(a)}</option>`).join('')}</select></div>
      <div class="field"><label>Note type</label><select id="new-note-kind"><option value="concepts">Concept</option><option value="procedures">Procedure</option><option value="references">Reference</option></select></div>
      <div class="field"><label>Title</label><input type="text" id="new-set-name" placeholder="e.g. Go channels" /></div>
      <div class="row">
        <button class="btn primary" id="new-set-create">Create vault note</button>
        <button class="btn" id="new-set-cancel">Cancel</button>
      </div>`);
    $('#new-set-cancel').addEventListener('click', closeModal);
    $('#new-set-create').addEventListener('click', async () => {
      const name = $('#new-set-name').value.trim();
      if (!name) return toast('Title required');
      const btn = $('#new-set-create'); btn.disabled = true; btn.textContent = 'Creating…';
      try {
        const created = await api('POST','/api/topics',{area:$('#new-note-area').value,kind:$('#new-note-kind').value,title:name});
        closeModal();
        await loadSets();
        await selectSet(created.id);
      } catch (e) { toast(e.message); btn.disabled = false; btn.textContent = 'Create vault note'; }
    });
    setTimeout(() => $('#new-set-name').focus(), 50);
  }

  $('#new-set-btn').addEventListener('click', promptNewSet);
  $('#empty-new-btn').addEventListener('click', promptNewSet);
  $('#add-questions-btn').addEventListener('click', () => promptQuestions(''));

  // init
  loadSets().catch((e) => { $('#empty-state').innerHTML = '<h2>Server unreachable</h2><p class="muted">' + esc(e.message) + '</p>'; });
})();
