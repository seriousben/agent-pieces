/* Shell boot: fetch the widget spec, mount the kit. The binding token
   arrives in the URL fragment (#t=...) and stays client-side: the server
   never sees it on page loads, and the kit attaches it only to action
   POSTs. */
(() => {
	function widgetID() {
		// Path shape: /w/<id>. IDs are base64url, so no decoding surprises.
		var parts = window.location.pathname.split("/").filter(Boolean);
		return parts.length >= 2 ? parts[1] : "";
	}

	// message renders a terminal state through the kit's styled card when the
	// kit is loaded, falling back to plain text if it is not (defensive: the
	// kit script is a sibling and normally present).
	function message(title, body) {
		if (window.__widgetKit?.message) {
			window.__widgetKit.message(title, body);
			return;
		}
		var root = document.getElementById("w-root");
		if (root) {
			root.textContent = body ? `${title} ${body}` : title;
		}
	}

	function showLoading() {
		// Render an immediate placeholder so the page is not a blank flash while
		// the spec fetch is in flight.
		var root = document.getElementById("w-root");
		if (root && root.textContent === "") {
			const p = document.createElement("p");
			p.className = "w-loading";
			p.textContent = "Loading form...";
			root.appendChild(p);
		}
	}

	function boot() {
		var id = widgetID();
		if (!id || !window.__widgetKit) {
			return;
		}
		showLoading();
		fetch(`/w/${encodeURIComponent(id)}/spec`, { credentials: "omit" })
			.then((res) => {
				if (!res.ok) {
					if (res.status === 410) {
						message("This session has ended", "You can close this tab.");
					} else {
						message("Widget not found", "This link may be wrong or expired.");
					}
					return null;
				}
				return res.json();
			})
			.then((spec) => {
				if (spec) {
					window.__widgetKit.mount(id, spec);
				}
			})
			.catch(() => {
				message("Could not load the widget", "Check your connection and try again.");
			});
	}

	if (document.readyState === "loading") {
		document.addEventListener("DOMContentLoaded", boot);
	} else {
		boot();
	}
})();
