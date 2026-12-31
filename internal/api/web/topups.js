"use strict";

function createAdminTopups({document, t, request, notice, reload, date}) {
  const dialog = document.getElementById("topup-dialog");
  if (!dialog) return null;
  const form = document.getElementById("topup-form");
  const {days, note, mode, target_date: targetDate} = form.elements;
  const submit = document.getElementById("topup-submit");
  const feedback = document.getElementById("topup-result");
  const resume = document.getElementById("topup-resume");
  const close = document.getElementById("topup-close");
  const summary = document.getElementById("topup-summary");
  const accounts = document.getElementById("topup-accounts");
  const storageKey = "bridge-admin-topup:" + document.body.dataset.accountId;
  const limit = 500;
  let pending = null, targets = [], busy = false;

  function cutoff(date) {
    return Date.parse(date + "T23:59:59+08:00");
  }
  function validOperation(operation) {
    if (!operation || typeof operation.note !== "string" || new TextEncoder().encode(operation.note).length > 1000) return false;
    if (operation.target_date !== undefined) {
      if (operation.days !== undefined || !/^\d{4}-\d{2}-\d{2}$/.test(operation.target_date) || !Number.isFinite(cutoff(operation.target_date))) return false;
    } else if (!Number.isInteger(operation.days) || operation.days < 1 || operation.days > 3650) return false;
    const items = operation.targets || [operation];
    const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
    return Array.isArray(items) && items.length > 0 && items.length <= limit &&
      items.every(item => item && uuid.test(item.account_id) && uuid.test(item.request_id) && typeof item.login === "string") &&
      new Set(items.map(item => item.account_id)).size === items.length &&
      new Set(items.map(item => item.request_id)).size === items.length;
  }
  try {
    const saved = JSON.parse(sessionStorage.getItem(storageKey) || "null");
    if (validOperation(saved)) pending = saved;
  } catch {}

  function updateSummary() {
    if (mode.value === "date") {
      const until = cutoff(targetDate.value);
      summary.hidden = !!pending || !Number.isFinite(until) || !targets.length;
      const skipped = targets.filter(item => Date.parse(item.expires_at) >= until).length;
      summary.textContent = summary.hidden ? "" : t("topup_date_summary", {changed: targets.length - skipped, skipped});
      return;
    }
    const value = Number(days.value);
    summary.hidden = targets.length < 2 || !Number.isInteger(value) || value < 1 || value > 3650;
    summary.textContent = summary.hidden ? "" : t("topup_summary", {count: targets.length, days: value});
  }
  function render() {
    const byDate = mode.value === "date";
    document.getElementById("topup-days-field").hidden = byDate;
    document.getElementById("topup-date-field").hidden = !byDate;
    document.getElementById("topup-help").textContent = t(byDate ? "topup_date_help" : "topup_help");
    resume.hidden = !pending;
    const locked = busy || !!pending;
    for (const radio of mode) radio.disabled = locked;
    days.disabled = locked || byDate;
    targetDate.disabled = locked || !byDate;
    note.disabled = locked;
    submit.disabled = close.disabled = busy;
    submit.textContent = t(pending ? "topup_retry" : "topup_confirm");
    updateSummary();
  }
  function open(selection) {
    if (busy) return;
    if (pending) {
      targets = pending.targets || [pending];
    } else {
      const users = Array.isArray(selection) ? selection : [selection];
      if (!users.length || users.length > limit || !users[0]) return;
      targets = users.map(user => ({account_id: user.id, login: user.login, expires_at: user.expires_at}));
    }
    const batch = targets.length > 1;
    const first = targets[0];
    document.getElementById("topup-title").textContent = t(batch ? "topup_batch" : "topup_title");
    document.getElementById("topup-account").textContent = batch ? t("topup_selected", {count: targets.length}) : first.login + " · " + first.account_id;
    const expiry = document.getElementById("topup-expiry");
    expiry.hidden = batch;
    expiry.textContent = batch ? "" : t("topup_current_expiry", {date: pending ? t("topup_check_result") : date(first.expires_at)});
    accounts.hidden = !batch;
    accounts.replaceChildren();
    if (batch) {
      for (const target of targets) {
        const row = document.createElement("li");
        row.textContent = target.login;
        if (!pending) {
          const current = document.createElement("span");
          current.className = "fine";
          current.textContent = date(target.expires_at);
          row.append(current);
        }
        accounts.append(row);
      }
    }
    mode.value = pending?.target_date ? "date" : "days";
    targetDate.min = new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 10);
    targetDate.value = pending?.target_date || "";
    days.value = pending?.days ?? 30;
    note.value = pending ? pending.note : "";
    feedback.textContent = pending ? t("topup_uncertain") : "";
    feedback.dataset.error = String(!!pending);
    render();
    dialog.showModal();
    (pending ? submit : days).focus();
  }

  function newOperation() {
    const items = targets.map(({account_id, login}) => ({account_id, login, request_id: crypto.randomUUID()}));
    const selection = items.length === 1 ? items[0] : {targets: items};
    const amount = mode.value === "date" ? {target_date: targetDate.value} : {days: Number(days.value)};
    return {...selection, ...amount, note: note.value.trim()};
  }
  async function send(operation) {
    const {days, target_date, note} = operation;
    const body = target_date ? {target_date, note} : {days, note};
    if (!operation.targets) {
      const result = await request(`/v1/admin/users/${operation.account_id}/topups`, "POST", {...body, request_id: operation.request_id});
      return [result];
    }
    const targets = operation.targets.map(({account_id, request_id}) => ({account_id, request_id}));
    const result = await request("/v1/admin/users/topups", "POST", {...body, targets});
    return result.topups;
  }
  function confirmed(receipt, item, operation) {
    if (receipt?.request_id !== item.request_id || receipt.account_id !== item.account_id ||
        receipt.days !== operation.days || receipt.target_date !== operation.target_date || !Number.isFinite(Date.parse(receipt.expires_at))) return false;
    if (!operation.target_date) return true;
    const until = cutoff(operation.target_date);
    const previous = Date.parse(receipt.previous_expires_at);
    if (previous >= until) return receipt.skipped === true && Date.parse(receipt.expires_at) === previous;
    return !receipt.skipped && Date.parse(receipt.expires_at) === until;
  }
  function completion(operation, receipts) {
    if (operation.target_date) {
      const skipped = receipts.filter(item => item.skipped).length;
      return t("topup_date_complete", {date: operation.target_date, changed: receipts.length - skipped, skipped});
    }
    if (operation.targets) return t("topup_batch_complete", {count: receipts.length, days: operation.days});
    return t("topup_complete", {login: operation.login, days: operation.days, date: date(receipts[0].expires_at)});
  }
  function showError(message) {
    feedback.textContent = message;
    feedback.dataset.error = "true";
  }
  function clearPending() {
    pending = null;
    try { sessionStorage.removeItem(storageKey); } catch {}
  }
  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (busy || !targets.length || !form.reportValidity()) return;
    const recovering = !!pending;
    const operation = pending || newOperation();
    if (!validOperation(operation)) return showError(t(mode.value === "date" ? "error_invalid_topup_date" : "error_invalid_topup"));
    try { sessionStorage.setItem(storageKey, JSON.stringify(operation)); }
    catch { return showError(t("topup_storage_failed")); }
    pending = operation;
    busy = true;
    feedback.textContent = t("topup_working");
    feedback.dataset.error = "false";
    render();
    try {
      const items = operation.targets || [operation];
      const receipts = await send(operation);
      if (!Array.isArray(receipts) || receipts.length !== items.length ||
          !receipts.every((receipt, i) => confirmed(receipt, items[i], operation))) throw Error("unconfirmed");
      clearPending();
      const completed = completion(operation, receipts);
      targets = [];
      feedback.textContent = completed;
      notice(completed);
      dialog.close();
      try { await reload(); } catch { notice(completed + " " + t("panels_load_failed"), true); }
      if (operation.targets || operation.target_date) document.getElementById("topup-selection-result").textContent = completed;
    } catch (error) {
      if (!recovering && error.status >= 400 && error.status < 500) clearPending();
      const message = operation.targets && error.code === "access_denied" ? t("topup_batch_denied") : error.message;
      showError(pending ? t("topup_uncertain") : message);
    } finally {
      busy = false;
      render();
    }
  });
  days.addEventListener("input", updateSummary);
  targetDate.addEventListener("input", updateSummary);
  for (const radio of mode) radio.addEventListener("change", () => {
    feedback.textContent = "";
    render();
  });
  close.addEventListener("click", () => { if (!busy) dialog.close(); });
  dialog.addEventListener("cancel", event => { if (busy) event.preventDefault(); });
  resume.addEventListener("click", () => open(null));
  render();
  return {open, limit};
}
