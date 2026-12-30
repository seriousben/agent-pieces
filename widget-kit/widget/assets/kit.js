/* Widget form kit: renders a JSON-Schema-subset form, client-side
   validation display, submit bar with busy state, idempotency key minted at
   load, 429/503 retry. CSP-safe: no eval, no inline script, textContent
   only. Vanilla JS, no dependencies. */

(() => {
	/* ---- state ---- */
	var state = {
		spec: null,
		widgetID: null,
		token: null,
		submitID: null,
		busy: false,
		submitCount: 0,
	};

	/* ---- helpers (CSP-safe rendering) ---- */
	function el(tag, attrs, text) {
		var node = document.createElement(tag);
		if (attrs) {
			Object.keys(attrs).forEach((k) => {
				node.setAttribute(k, attrs[k]);
			});
		}
		if (text !== undefined && text !== null) {
			node.textContent = String(text); // the only text path: never inject markup
		}
		return node;
	}

	function readFragmentToken() {
		// Token arrives in the URL fragment (#t=...), never the query string.
		var m = /(?:^|[#&])t=([A-Za-z0-9_-]+)/.exec(window.location.hash || "");
		return m ? m[1] : null;
	}

	function mintSubmitID() {
		var b = new Uint8Array(16);
		if (window.crypto?.getRandomValues) {
			window.crypto.getRandomValues(b);
		} else {
			for (let i = 0; i < b.length; i++) {
				b[i] = Math.floor(Math.random() * 256);
			}
		}
		var alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
		var out = "";
		for (let j = 0; j < b.length; j++) {
			out += alphabet[b[j] % 64];
		}
		return out;
	}

	function isRequired(spec, name) {
		return (spec.required || []).indexOf(name) >= 0;
	}

	/* ---- placeholder + constraint hints ---- */
	function placeholderFor(p) {
		// Format-derived examples take priority. No placeholder for plain text:
		// the description becomes visible help text instead.
		if (p.format === "email") {
			return "you@example.com";
		}
		if (p.format === "uri" || p.format === "url") {
			return "https://example.com";
		}
		if (p.format === "date") {
			return "YYYY-MM-DD";
		}
		if (p.format === "date-time") {
			return "YYYY-MM-DDTHH:MM";
		}
		return "";
	}

	function constraintHint(p) {
		if (p.type === "integer" || p.type === "number") {
			const hasMin = p.minimum !== undefined && p.minimum !== null;
			const hasMax = p.maximum !== undefined && p.maximum !== null;
			if (hasMin && hasMax) {
				return `Between ${p.minimum} and ${p.maximum}`;
			}
			if (hasMin) {
				return `Minimum ${p.minimum}`;
			}
			if (hasMax) {
				return `Maximum ${p.maximum}`;
			}
			return "";
		}
		if (p.type === "string" || p.type === undefined) {
			const lo = p.minLength;
			const hi = p.maxLength;
			const hasLo = lo !== undefined && lo !== null;
			const hasHi = hi !== undefined && hi !== null;
			if (hasLo && hasHi) {
				return `${lo}-${hi} characters`;
			}
			if (hasLo) {
				return `At least ${lo} characters`;
			}
			if (hasHi) {
				return `Up to ${hi} characters`;
			}
			return "";
		}
		return "";
	}

	/* ---- spec -> form ---- */
	function renderForm(spec) {
		var root = el("form", { class: "w-form", novalidate: "novalidate" });
		var props = spec.properties || {};
		var order = orderedNames(spec, props);
		order.forEach((name) => {
			root.appendChild(renderField(name, props[name], spec));
		});
		root.appendChild(renderSubmitBar(spec));
		return root;
	}

	function orderedNames(spec, props) {
		var names = Object.keys(props).sort();
		var hints = spec.hints?.["*"];
		if (hints?.order?.length) {
			const seen = {};
			const ordered = [];
			hints.order.forEach((n) => {
				if (props[n] && !seen[n]) {
					ordered.push(n);
					seen[n] = true;
				}
			});
			names.forEach((n) => {
				if (!seen[n]) {
					ordered.push(n);
				}
			});
			return ordered;
		}
		return names;
	}

	function renderField(name, p, spec) {
		var wrap = el("div", { class: "w-field", "data-field": name });
		var fieldID = `f-${name}`;
		var errID = `${fieldID}-err`;
		var hintID = `${fieldID}-hint`;
		var required = isRequired(spec, name);

		// Radio and checkbox groups are not a single input, so their main label
		// points at the group via aria, not for/id. Single inputs use for/id.
		var isGroup = (p.type === "array" && p.items) || p.type === "boolean" || (p.enum && !usesSelect(name, p, spec));

		var labelAttrs = { class: "w-label" };
		if (!isGroup) {
			labelAttrs.for = fieldID;
		}
		var label = el("label", labelAttrs);
		label.appendChild(el("span", { class: "w-label-text" }, p.title || name));
		if (required) {
			label.appendChild(el("span", { class: "w-req", "aria-hidden": "true" }, " *"));
		}
		wrap.appendChild(label);

		if (p.description) {
			wrap.appendChild(el("p", { class: "w-desc" }, p.description));
		}

		var input = buildInput(name, p, spec, fieldID);
		wrap.appendChild(input);

		var hintText = constraintHint(p);
		if (hintText) {
			wrap.appendChild(el("p", { class: "w-hint", id: hintID }, hintText));
		}

		wrap.appendChild(el("p", { class: "w-err", id: errID, "data-err": name, role: "alert" }));

		// Constraints go on the control so a reader announces them and the browser
		// enforces the limits.
		var each = controlElements(input);
		var describedBy = each.length === 0 ? null : hintText ? `${hintID} ${errID}` : errID;
		each.forEach((c) => {
			if (describedBy) {
				c.setAttribute("aria-describedby", describedBy);
			}
			setRequiredState(c, p, required);
			applyNativeConstraints(c, p);
		});

		return wrap;
	}

	// The controls a field's aria and constraints apply to: the one input, or
	// every member of a group.
	function controlElements(input) {
		if (input.tagName === "INPUT" || input.tagName === "SELECT" || input.tagName === "TEXTAREA") {
			return [input];
		}
		var found = [];
		input.querySelectorAll("input").forEach((c) => {
			found.push(c);
		});
		return found;
	}

	// A multi-select carries aria-required only: native `required` on a checkbox
	// means "tick every box".
	function setRequiredState(ctl, p, required) {
		if (!required) {
			return;
		}
		ctl.setAttribute("aria-required", "true");
		if (p.type === "array") {
			return;
		}
		ctl.setAttribute("required", "");
	}

	// The browser stops a bad answer early; the server validates anyway.
	function applyNativeConstraints(ctl, p) {
		if (isSet(p.maxLength)) {
			ctl.setAttribute("maxlength", p.maxLength);
		}
		if (isSet(p.minLength)) {
			ctl.setAttribute("minlength", p.minLength);
		}
		var auto = autocompleteFor(p);
		if (auto) {
			ctl.setAttribute("autocomplete", auto);
		}
		if (p.type === "integer" || p.type === "number") {
			ctl.setAttribute("inputmode", "numeric");
		}
	}

	function isSet(v) {
		return v !== undefined && v !== null;
	}

	// Only the formats whose meaning a browser can autofill.
	var AUTOCOMPLETE = { email: "email", uri: "url" };

	function autocompleteFor(p) {
		return AUTOCOMPLETE[p.format] || "";
	}

	function usesSelect(name, p, spec) {
		var hint = spec.hints?.[name] || {};
		return p.enum && (p.enum.length > 4 || (hint.multiselect !== true && p.enum.length > 3));
	}

	function buildInput(name, p, spec, fieldID) {
		var input;
		if (p.type === "array" && p.items) {
			input = renderMulti(name, p, fieldID);
		} else if (p.type === "boolean") {
			input = renderBool(name, fieldID);
		} else if (usesSelect(name, p, spec)) {
			input = renderSelect(name, p, fieldID);
		} else if (p.enum) {
			input = renderRadios(name, p, fieldID);
		} else if (p.format === "date" || p.format === "date-time") {
			input = el("input", { type: p.format === "date" ? "date" : "datetime-local", name: name, id: fieldID });
			applyPlaceholder(input, p);
		} else if (p.type === "integer" || p.type === "number") {
			input = el("input", { type: "number", name: name, id: fieldID, step: p.type === "integer" ? "1" : "any" });
			if (p.minimum !== undefined) {
				input.setAttribute("min", p.minimum);
			}
			if (p.maximum !== undefined) {
				input.setAttribute("max", p.maximum);
			}
		} else if ((p.maxLength || 0) > 120) {
			input = el("textarea", { name: name, id: fieldID, rows: "4" });
			applyPlaceholder(input, p);
		} else {
			input = el("input", {
				type: p.format === "uri" ? "url" : p.format === "email" ? "email" : "text",
				name: name,
				id: fieldID,
			});
			applyPlaceholder(input, p);
		}
		return input;
	}

	function applyPlaceholder(input, p) {
		var ph = placeholderFor(p);
		if (ph) {
			input.setAttribute("placeholder", ph);
		}
	}

	function renderRadios(name, p, fieldID) {
		var box = el("div", { class: "w-radios", role: "radiogroup", id: fieldID, "aria-label": p.title || name });
		p.enum.forEach((opt) => {
			var id = `${fieldID}-${opt}`;
			var row = el("label", { class: "w-radio", for: id });
			row.appendChild(el("input", { type: "radio", name: name, id: id, value: opt }));
			row.appendChild(el("span", {}, opt));
			box.appendChild(row);
		});
		return box;
	}

	function renderSelect(name, p, fieldID) {
		var sel = el("select", { name: name, id: fieldID });
		sel.appendChild(el("option", { value: "" }, "Choose..."));
		p.enum.forEach((opt) => {
			sel.appendChild(el("option", { value: opt }, opt));
		});
		return sel;
	}

	function renderMulti(name, p, fieldID) {
		var box = el("div", { class: "w-multi", role: "group", id: fieldID, "aria-label": p.title || name });
		(p.items.enum || []).forEach((opt) => {
			var id = `${fieldID}-${opt}`;
			var row = el("label", { class: "w-check", for: id });
			row.appendChild(el("input", { type: "checkbox", name: name, value: opt, id: id }));
			row.appendChild(el("span", {}, opt));
			box.appendChild(row);
		});
		return box;
	}

	function renderBool(name, fieldID) {
		var box = el("div", { class: "w-bool" });
		var row = el("label", { class: "w-check", for: fieldID });
		row.appendChild(el("input", { type: "checkbox", name: name, value: "true", id: fieldID }));
		row.appendChild(el("span", {}, "Yes"));
		box.appendChild(row);
		return box;
	}

	// renderSubmitBar builds a form's submit row. A form with required fields
	// also offers "Submit what I have": the user may know some answers and want
	// the agent moving with those, so the form answers with {partial: true} and
	// whatever is filled in.
	function renderSubmitBar(spec) {
		var bar = el("div", { class: "w-submitbar" });
		var btn = el("button", { type: "submit", class: "w-submit" }, "Submit");
		bar.appendChild(btn);
		if (spec && (spec.required || []).length > 0) {
			const part = el("button", { type: "submit", class: "w-submit w-secondary" }, "Submit what I have");
			part.addEventListener("click", (ev) => {
				ev.preventDefault();
				submitPartial(bar.closest("form"), spec, part);
			});
			bar.appendChild(part);
		}
		bar.appendChild(el("span", { class: "w-status", role: "status" }));
		return bar;
	}

	// submitPartial sends whatever the form holds, marked partial, so a required
	// field left empty is a deliberate omission rather than a mistake.
	function submitPartial(form, spec, btn) {
		if (!form || state.busy) {
			return;
		}
		var values = {};
		Object.keys(spec.properties || {}).forEach((name) => {
			var field = form.querySelector(`[data-field="${name}"]`);
			if (!field) {
				return;
			}
			var value = readField(field, spec.properties[name]);
			if (value !== undefined) {
				values[name] = value;
			}
		});
		if (Object.keys(values).length === 0) {
			const status = form.querySelector(".w-status");
			if (status) {
				status.textContent = "Fill at least one field, or Not now.";
			}
			return;
		}
		values.partial = true;
		postResponse(values, form.querySelector(".w-status"), [btn, form.querySelector(".w-submit")]);
	}

	/* ---- collect + validate ---- */
	// readField returns one field's value, undefined when it is unanswered.
	// Shared by the full submit and the partial submit so the two can never read
	// a field shape differently.
	function readField(field, p) {
		if (p.type === "array") {
			const picked = [];
			field.querySelectorAll('input[type="checkbox"]:checked').forEach((cb) => {
				picked.push(cb.value);
			});
			return picked.length === 0 ? undefined : picked;
		}
		if (p.type === "boolean") {
			const cb = field.querySelector('input[type="checkbox"]');
			return cb?.checked ? true : undefined;
		}
		if (p.enum) {
			const checked = field.querySelector("input:checked");
			const sel = field.querySelector("select");
			const raw = checked ? checked.value : sel ? sel.value : "";
			return raw === "" ? undefined : raw;
		}
		var inp = field.querySelector("input, textarea");
		var txt = inp && inp.value !== "" ? inp.value : undefined;
		if (txt === undefined) {
			return undefined;
		}
		return p.type === "integer" || p.type === "number" ? Number(txt) : txt;
	}

	function collect(root, spec) {
		var values = {};
		var errors = [];
		Object.keys(spec.properties || {}).forEach((name) => {
			var p = spec.properties[name];
			var field = root.querySelector(`[data-field="${name}"]`);
			var errEl = field.querySelector(".w-err");
			errEl.textContent = "";
			var value = readField(field, p);

			if (value === undefined) {
				if ((spec.required || []).indexOf(name) >= 0) {
					errors.push(`${name} is required`);
					errEl.textContent = "Required";
					markField(field, true);
					return;
				}
				markField(field, false);
				return;
			}
			values[name] = value;
			markField(field, false);
		});
		return { values: values, errors: errors };
	}

	// Marks every control of a field invalid together, so a group reads as one
	// field to a screen reader.
	function markField(field, invalid) {
		field.querySelectorAll("input, select, textarea").forEach((c) => {
			if (invalid) {
				c.setAttribute("aria-invalid", "true");
			} else {
				c.removeAttribute("aria-invalid");
			}
		});
	}

	/* ---- submit with retry (429/503) ---- */
	function submit(root, spec) {
		if (state.busy) {
			return;
		}
		var parsed = collect(root, spec || state.spec);
		var status = root.querySelector(".w-status");
		if (parsed.errors.length > 0) {
			status.textContent = "Fix the highlighted fields.";
			return;
		}
		var btn = root.querySelector(".w-submit");
		postResponse(parsed.values, status, [btn]);
	}

	// postResponse is the shared POST path for every kind: the form submit and
	// the catalog kinds (notice/confirm/choose/actions/review/checklist) all funnel their
	// small response map through here. It guards double-sends, disables the
	// given buttons, and drives the shared response handling: 200 and 409 are
	// success, and 429 and 503 retry.
	function postResponse(fields, status, buttons) {
		if (state.busy) {
			return;
		}
		state.busy = true;
		(buttons || []).forEach((b) => {
			if (b) {
				b.disabled = true;
			}
		});
		if (status) {
			status.textContent = "Submitting...";
		}

		var body = JSON.stringify({
			widgetID: state.widgetID,
			submitID: state.submitID, // same key across retries: idempotency
			fields: fields || {},
		});
		postAction(body, 0, status, buttons || []);
	}

	function postAction(body, attempt, status, btns) {
		fetch(`/w/${encodeURIComponent(state.widgetID)}/action`, {
			method: "POST",
			headers: {
				"Content-Type": "application/json",
				"X-Widget-Token": state.token || "",
			},
			credentials: "omit",
			body: body,
		})
			.then((res) => {
				if (res.status === 200 || res.status === 409) {
					// 200 accepted, 409 = already accepted (replay): both are success
					// from the user's point of view.
					state.busy = false;
					showSuccess(res.status === 409);
					return;
				}
				if ((res.status === 429 || res.status === 503) && attempt < 3) {
					const retryAfter = parseInt(res.headers.get("Retry-After") || "0", 10);
					const wait = (retryAfter > 0 ? retryAfter : 2 * (attempt + 1)) * 1000;
					if (status) {
						status.textContent = "Busy, retrying...";
					}
					setTimeout(() => {
						postAction(body, attempt + 1, status, btns);
					}, wait);
					return;
				}
				state.busy = false;
				enableButtons(btns);
				res.text().then((t) => {
					if (status) {
						status.textContent = summarizeError(res.status, t);
					}
				});
			})
			.catch(() => {
				if (attempt < 3) {
					if (status) {
						status.textContent = "Network error, retrying...";
					}
					setTimeout(() => {
						postAction(body, attempt + 1, status, btns);
					}, 2000);
					return;
				}
				state.busy = false;
				enableButtons(btns);
				if (status) {
					status.textContent = "Could not reach the server.";
				}
			});
	}

	// enableButtons re-enables the buttons after a recoverable failure.
	function enableButtons(btns) {
		if (!btns) {
			return;
		}
		var list = btns.length !== undefined ? btns : [btns];
		for (let i = 0; i < list.length; i++) {
			if (list[i]) {
				list[i].disabled = false;
			}
		}
	}

	function summarizeError(status, bodyText) {
		var short = (bodyText || "").slice(0, 160);
		if (status === 410) {
			return "This widget's session ended.";
		}
		if (status === 401 || status === 403) {
			return "Not authorized (bad or expired link).";
		}
		if (status === 422) {
			return `Server rejected the values: ${short}`;
		}
		return `Error ${status}: ${short}`;
	}

	/* ---- terminal states ---- */
	function showSuccess(replay) {
		var mountPoint = document.getElementById("w-root");
		if (!mountPoint) {
			return;
		}
		mountPoint.textContent = "";

		var card = el("div", { class: "w-message" });
		card.appendChild(el("div", { class: "w-message-icon", "aria-hidden": "true" }, "\u2713"));
		card.appendChild(el("h1", { class: "w-message-title" }, replay ? "Already sent" : "Sent"));
		card.appendChild(el("p", { class: "w-message-body" }, "You can close this tab and return to your conversation."));
		var btn = el("button", { type: "button", class: "w-submit w-close" }, "Close tab");
		btn.addEventListener("click", () => {
			window.close();
		});
		card.appendChild(btn);
		mountPoint.appendChild(card);

		// Browsers block closing tabs the script did not open, so this is a
		// best-effort nicety: the button + message are the guaranteed path.
		try {
			window.close();
		} catch (_e) {
			/* ignore */
		}
	}

	// renderMessage builds a centered card for non-form terminal states
	// (errors, ended session, not found). Shared by the shell via the global.
	function renderMessage(title, body) {
		var mountPoint = document.getElementById("w-root");
		if (!mountPoint) {
			return;
		}
		mountPoint.textContent = "";
		var card = el("div", { class: "w-message" });
		card.appendChild(el("h1", { class: "w-message-title" }, title));
		if (body) {
			card.appendChild(el("p", { class: "w-message-body" }, body));
		}
		mountPoint.appendChild(card);
	}

	function focusFirstField(form) {
		var first = form.querySelector("input, select, textarea");
		if (first && typeof first.focus === "function") {
			try {
				first.focus();
			} catch (_e) {
				/* ignore */
			}
		}
	}

	/* ---- catalog kinds (notice, confirm, choose, actions, review, checklist) ----
     Each builds its DOM with el() only (CSP-safe: textContent, no markup) and
     wires button clicks to postResponse(fields), the shared POST path that
     ends in showSuccess(). One decisive click per decision. */

	// renderContext appends the optional body paragraph shared by every catalog
	// kind. Title and description are already rendered by mount().
	function renderContext(root, spec) {
		if (spec.body) {
			root.appendChild(el("p", { class: "w-body" }, spec.body));
		}
	}

	// makeStatus appends and returns the status line the catalog kinds share for
	// "Submitting..." / retry / error text.
	function makeStatus(root) {
		var s = el("p", { class: "w-status", role: "status" });
		root.appendChild(s);
		return s;
	}

	// freeAnswerBar renders the two answers a fixed list cannot hold: a
	// free-text box (the user's own words, sent as {free_text}) and a "Not now"
	// button ({deferred: true}). A chat card offers the same two, so the
	// browser fallback never asks for less than a chat surface.
	function freeAnswerBar(spec, status, buttons) {
		var owned = buttons || [];
		var bar = el("div", { class: "w-actions w-free" });
		var input = el("input", {
			type: "text",
			class: "w-free-text",
			"aria-label": "Your own answer",
			placeholder: "Or reply in your own words...",
		});
		var send = el("button", { type: "button", class: "w-submit w-secondary" }, "Reply");
		send.addEventListener("click", () => {
			var text = (input.value || "").trim();
			if (text === "") {
				status.textContent = "Type an answer first.";
				return;
			}
			postResponse({ free_text: text }, status, owned.concat([send]));
		});
		input.addEventListener("keydown", (ev) => {
			if (ev.key === "Enter") {
				ev.preventDefault();
				send.click();
			}
		});
		bar.appendChild(input);
		bar.appendChild(send);
		var all = owned.concat([send]);
		if (spec.kind !== "notice") {
			const defer = el("button", { type: "button", class: "w-submit w-secondary" }, "Not now");
			defer.addEventListener("click", () => {
				postResponse({ deferred: true }, status, all);
			});
			bar.appendChild(defer);
		}
		return bar;
	}

	// otherAnswerAllowed: allow_other defaults to on for the decision kinds, and
	// a notice never takes an answer.
	function otherAnswerAllowed(spec) {
		if (spec.kind === "notice") {
			return false;
		}
		return spec.allow_other !== false;
	}

	// notice: display only. A single Done button sends an empty map ({}) so the
	// agent can continue, then the success card shows.
	function renderNotice(spec) {
		var root = el("div", { class: "w-catalog w-notice" });
		renderContext(root, spec);
		var status = makeStatus(root);
		var bar = el("div", { class: "w-actions" });
		var done = el("button", { type: "button", class: "w-submit" }, "Done");
		done.addEventListener("click", () => {
			postResponse({}, status, [done]);
		});
		bar.appendChild(done);
		root.appendChild(bar);
		return root;
	}

	// confirm: two buttons. Confirm (teal) sends {choice:"confirm"}; cancel
	// (outline) sends {choice:"cancel"}.
	function renderConfirm(spec) {
		var root = el("div", { class: "w-catalog w-confirm" });
		renderContext(root, spec);
		var status = makeStatus(root);
		var cc = confirmCancelBar(spec, status);
		root.appendChild(cc.bar);
		if (otherAnswerAllowed(spec)) {
			root.appendChild(freeAnswerBar(spec, status, cc.buttons));
		}
		return root;
	}

	// The shared confirm/cancel row for confirm and review. Returns the row and
	// its buttons, so freeAnswerBar gets an array without a DOM query.
	function confirmCancelBar(spec, status) {
		var bar = el("div", { class: "w-actions" });
		var cancel = el("button", { type: "button", class: "w-submit w-secondary" }, spec.cancel || "Cancel");
		// Red means destructive, and only then: a confirm that cannot destroy
		// anything is the accent button.
		var confirmClass = `w-submit${spec.destructive ? " w-danger" : ""}`;
		var confirm = el("button", { type: "button", class: confirmClass }, spec.confirm || "Confirm");
		var both = [cancel, confirm];
		cancel.addEventListener("click", () => {
			postResponse({ choice: "cancel" }, status, both);
		});
		confirm.addEventListener("click", () => {
			postResponse({ choice: "confirm" }, status, both);
		});
		// Cancel first (visually secondary, left), confirm as the primary action.
		bar.appendChild(cancel);
		bar.appendChild(confirm);
		return { bar: bar, buttons: both };
	}

	// optValue/optLabel/optDesc read a choose option in either authored shape:
	// a bare string (value and label are the same), or a {value, label,
	// description} object carrying a short label and an optional help line.
	function optValue(o) {
		return typeof o === "string" ? o : o?.value || "";
	}
	function optLabel(o) {
		return (typeof o === "object" && o && o.label) || optValue(o);
	}
	function optDesc(o) {
		return (typeof o === "object" && o && o.description) || "";
	}

	// choose: pick one from options. Click-to-send buttons (one click, no
	// separate submit); sends {choice: "<value>"}. A short label rides on the
	// button, the option's description above it, so a sentence-length option
	// reads as a short choice with its context beside it.
	function renderChoose(spec) {
		var root = el("div", { class: "w-catalog w-choose" });
		renderContext(root, spec);
		var status = makeStatus(root);
		var opts = (spec.options || []).slice();
		// The recommended option goes first and takes the accent, so the fastest
		// path is also the visible one.
		opts.sort((a, b) => (isRecommended(b) ? 1 : 0) - (isRecommended(a) ? 1 : 0));
		var bar = el("div", { class: "w-actions w-actions-col" });
		var all = [];
		opts.forEach((opt) => {
			var value = optValue(opt);
			var rec = isRecommended(opt);
			var b = el(
				"button",
				{ type: "button", class: `w-submit ${rec ? "" : "w-secondary "}w-option` },
				optLabel(opt),
			);
			all.push(b);
			b.addEventListener("click", () => {
				postResponse({ choice: value }, status, all);
			});
			bar.appendChild(b);
			var desc = optDesc(opt);
			if (desc) {
				bar.appendChild(el("p", { class: "w-desc" }, desc));
			}
		});
		root.appendChild(bar);
		if (otherAnswerAllowed(spec)) {
			root.appendChild(freeAnswerBar(spec, status, all));
		}
		return root;
	}

	// isRecommended reads an option's recommended flag (always false for a bare
	// string option).
	function isRecommended(o) {
		return typeof o === "object" && o !== null && o.recommended === true;
	}

	// actions: click one of N labeled actions. Sends {action: "<label>"}.
	function renderActions(spec) {
		var root = el("div", { class: "w-catalog w-actions-kind" });
		renderContext(root, spec);
		var status = makeStatus(root);
		var acts = spec.actions || [];
		var bar = el("div", { class: "w-actions w-actions-col" });
		var all = [];
		acts.forEach((label) => {
			var b = el("button", { type: "button", class: "w-submit w-secondary w-option" }, label);
			all.push(b);
			b.addEventListener("click", () => {
				postResponse({ action: label }, status, all);
			});
			bar.appendChild(b);
		});
		root.appendChild(bar);
		if (otherAnswerAllowed(spec)) {
			root.appendChild(freeAnswerBar(spec, status, all));
		}
		return root;
	}

	// The key-value rows, shared by a standalone review and a review child.
	function renderReviewList(items) {
		var list = el("dl", { class: "w-review-list" });
		items.forEach((it) => {
			var row = el("div", { class: "w-review-row" });
			row.appendChild(el("dt", { class: "w-review-label" }, it?.label || ""));
			row.appendChild(el("dd", { class: "w-review-value" }, it?.value || ""));
			list.appendChild(row);
		});
		return list;
	}

	// review: key-value summary (read-only) plus confirm/cancel.
	function renderReview(spec) {
		var root = el("div", { class: "w-catalog w-review" });
		renderContext(root, spec);
		var items = spec.items || [];
		if (items.length) {
			root.appendChild(renderReviewList(items));
		}
		var status = makeStatus(root);
		var cc = confirmCancelBar(spec, status);
		root.appendChild(cc.bar);
		if (otherAnswerAllowed(spec)) {
			root.appendChild(freeAnswerBar(spec, status, cc.buttons));
		}
		return root;
	}

	// checklist: checkbox rows with optional per-item selects, finished by
	// footer action buttons (a Submit fallback when none declared). The body
	// is a list; the footer buttons complete the whole widget, sending
	// {checked: [id...], choices: {id: option}, action: label}.
	function renderChecklist(spec) {
		var root = el("div", { class: "w-catalog w-checklist" });
		renderContext(root, spec);
		var items = spec.items || [];
		var list = el("div", { class: "w-check-list" });
		items.forEach((it) => {
			var id = it?.id || it?.label || "";
			var row = el("div", { class: "w-check-row" });
			var cbID = `w-ck-${id}`;
			var cb = el("input", { type: "checkbox", id: cbID, value: id });
			if (it?.checked) {
				cb.checked = true;
			}
			cb.addEventListener("change", () => {
				row.classList.toggle("w-check-on", cb.checked);
			});
			var lab = el("label", { class: "w-check-label", for: cbID });
			lab.appendChild(cb);
			lab.appendChild(el("span", {}, it?.label || id));
			row.appendChild(lab);
			if (it?.options?.length) {
				const sel = el("select", { "aria-label": `${it.label || id} choice` });
				const selOpts = it.options;
				const chosen = it?.selected || "";
				selOpts.forEach((opt) => {
					var o = el("option", { value: opt }, opt);
					if (opt === chosen) {
						o.selected = true;
					}
					sel.appendChild(o);
				});
				if (!chosen) {
					sel.appendChild(el("option", { value: "" }, "Choose..."));
					sel.value = "";
				}
				sel.setAttribute("data-ck-choices", id);
				row.appendChild(sel);
			}
			list.appendChild(row);
		});
		root.appendChild(list);

		var status = makeStatus(root);
		var acts = spec.actions || ["Submit"];
		var bar = el("div", { class: "w-actions" });
		var all = [];
		acts.forEach((label, i) => {
			var b = el(
				"button",
				{ type: "button", class: `w-submit${i === acts.length - 1 ? "" : " w-secondary"}` },
				label,
			);
			all.push(b);
			b.addEventListener("click", () => {
				var fields = { checked: [], choices: {} };
				list.querySelectorAll("input[type='checkbox']").forEach((cb) => {
					if (cb.checked) {
						fields.checked.push(cb.value);
					}
				});
				list.querySelectorAll("select[data-ck-choices]").forEach((sel) => {
					if (sel.value !== "") {
						fields.choices[sel.getAttribute("data-ck-choices")] = sel.value;
					}
				});
				if (acts.length > 1) {
					fields.action = label;
				}
				postResponse(fields, status, all);
			});
			bar.appendChild(b);
		});
		root.appendChild(bar);
		return root;
	}

	// renderUnsupported degrades gracefully when a caller passes a kind the kit
	// does not know. Lenient by design: show a friendly card, never crash.
	function renderUnsupported(_spec) {
		var root = el("div", { class: "w-catalog w-unsupported" });
		root.appendChild(
			el(
				"p",
				{ class: "w-body" },
				"This widget uses a control this page cannot show. Return to your " + "conversation to continue.",
			),
		);
		return root;
	}

	// renderByKind maps a spec kind to its renderer. Unknown kinds degrade.
	// Used for both the top-level widget and each container child, so it also
	// handles form and the containers themselves (recursively via renderChild).
	function renderByKind(spec) {
		switch (spec.kind) {
			case "notice":
				return renderNotice(spec);
			case "confirm":
				return renderConfirm(spec);
			case "choose":
				return renderChoose(spec);
			case "actions":
				return renderActions(spec);
			case "review":
				return renderReview(spec);
			case "checklist":
				return renderChecklist(spec);
			case "form":
				return renderFormWidget(spec);
			case "stack":
				return renderContainer(spec, "stack", false);
			case "columns":
				return renderContainer(spec, "columns", false);
			default:
				return renderUnsupported(spec);
		}
	}

	/* ---- containers (stack, columns) ----
     A container composes child widgets with layout. Each child is a full spec
     of any kind (notice, confirm, ..., or a nested container), rendered in
     order via renderChild. Response model is unchanged: one flat map, no
     aggregation. Every interactive child wires its terminal action to the
     shared postResponse via the same per-kind renderers, and the module-level
     state.busy guard means the FIRST terminal action wins and completes the
     whole widget (showSuccess). No container-level submit bar. Recursion is
     bounded: a caller only serves a spec that already compiled within the
     depth/children/total-node caps, so the child tree the kit walks is
     finite. */

	// A container with no controls anywhere in its subtree would have no way
	// out, so it carries the "Not now" deferral the chat card has. Only the
	// outermost level draws it: every level shares one answer.
	function renderContainer(spec, direction, nested) {
		var cls = direction === "columns" ? "w-container w-columns" : "w-container w-stack";
		var root = el("div", { class: cls });
		var children = spec.children || [];
		children.forEach((child) => {
			root.appendChild(renderChild(child));
		});
		if (!nested && !hasDecision(children)) {
			const status = makeStatus(root);
			const defer = el("button", { type: "button", class: "w-submit w-secondary" }, "Not now");
			defer.addEventListener("click", () => {
				postResponse({ deferred: true }, status, [defer]);
			});
			const bar = el("div", { class: "w-actions" });
			bar.appendChild(defer);
			root.appendChild(bar);
		}
		return root;
	}

	// Whether a container's subtree carries any control, so it knows whether it
	// needs its own way out.
	function hasDecision(children) {
		return children.some((child) => {
			if (!child || typeof child !== "object" || isDisplayContext(child)) {
				return false;
			}
			if (isContainer(child)) {
				return hasDecision(child.children || []);
			}
			return true;
		});
	}

	function isContainer(child) {
		return child.kind === "stack" || child.kind === "columns";
	}

	function renderChild(child) {
		if (!child || typeof child !== "object") {
			return renderUnsupported({});
		}
		var wrap = el("div", { class: "w-child" });
		if (child.title) {
			wrap.appendChild(el("h2", { class: "w-container-title" }, child.title));
		}
		if (child.description) {
			wrap.appendChild(el("p", { class: "w-child-desc" }, child.description));
		}
		if (isDisplayContext(child)) {
			wrap.appendChild(renderDisplayChild(child));
			return wrap;
		}
		// A nested container draws no deferral of its own.
		if (isContainer(child)) {
			wrap.appendChild(renderContainer(child, child.kind, true));
			return wrap;
		}
		wrap.appendChild(renderByKind(child));
		return wrap;
	}

	// A child that only shows information, so it cannot complete the widget.
	function isDisplayContext(child) {
		return child.kind === "notice" || child.kind === "review";
	}

	// The same body and rows as its standalone renderer, without the controls.
	function renderDisplayChild(child) {
		var root = el("div", { class: "w-catalog" });
		renderContext(root, child);
		if (child.kind === "review") {
			const items = child.items || [];
			if (items.length) {
				root.appendChild(renderReviewList(items));
			}
		}
		return root;
	}

	// renderFormWidget builds the form and wires its submit event to the shared
	// submit path. Shared by mount() (top-level form) and renderChild (a form
	// nested in a container). A form child's submit still calls postResponse
	// (through submit()), so it participates in the one-response / first-action
	// -wins contract with every other interactive child.
	function renderFormWidget(spec) {
		var form = renderForm(spec);
		form.addEventListener("submit", (ev) => {
			ev.preventDefault();
			submit(form, spec);
		});
		return form;
	}

	/* ---- boot: called by the shell with the fetched spec ---- */
	window.__widgetKit = {
		mount: (widgetID, spec) => {
			state.widgetID = widgetID;
			state.spec = spec;
			state.token = readFragmentToken();
			state.submitID = mintSubmitID();
			var mountPoint = document.getElementById("w-root");
			if (!mountPoint) {
				return;
			}
			mountPoint.textContent = "";

			// The browser tab title reflects the form so multiple open tabs are
			// distinguishable.
			document.title = spec.title || "Form";

			// Title first, then description: the prompt reads under the heading.
			mountPoint.appendChild(el("h1", { class: "w-title" }, spec.title || "Form"));
			if (spec.description) {
				mountPoint.appendChild(el("p", { class: "w-prompt" }, spec.description));
			}

			// Branch on kind. form keeps its original renderer; the catalog kinds
			// (notice, confirm, choose, actions, review) each render their own DOM;
			// the containers (stack, columns) compose children. Unknown kinds degrade
			// to a friendly card. Default to form when no kind is present.
			var kind = spec.kind || "form";
			spec.kind = kind;
			var rendered = renderByKind(spec);
			mountPoint.appendChild(rendered);
			if (kind === "form") {
				focusFirstField(rendered);
			}
		},
		message: (title, body) => {
			renderMessage(title, body);
		},
	};
})();
