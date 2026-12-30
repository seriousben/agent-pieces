/* Bridge JS: MCP Apps subset over JSON-RPC 2.0 postMessage.
   The widget iframe is the MCP client; the shell page is the MCP Apps
   host. Pinned subset: ui/initialize, ui/notifications/initialized,
   ui/notifications/tool-input, ui/notifications/tool-result, tools/call,
   ping. The shell forwards tools/call to the host backend as the action
   POST; this bridge exposes that to a host page embedding the widget. */

(() => {
	var PROTOCOL_VERSION = "2026-01-26";
	var pending = {};
	var nextID = 1;
	var hostOrigin = null; // locked at first inbound message

	function send(method, params) {
		// One notification: no id, no reply expected.
		if (window.parent === window) {
			return;
		} // standalone: no host
		window.parent.postMessage({ jsonrpc: "2.0", method: method, params: params }, hostOrigin || "*");
	}

	function request(method, params) {
		return new Promise((resolve, reject) => {
			// Nobody answers a standalone page, and posting would come back to our
			// own listener. Resolve empty.
			if (window.parent === window) {
				resolve(null);
				return;
			}
			var id = nextID++;
			pending[id] = { resolve: resolve, reject: reject };
			window.parent.postMessage({ jsonrpc: "2.0", id: id, method: method, params: params }, hostOrigin || "*");
		});
	}

	function onMessage(ev) {
		if (hostOrigin === null) {
			hostOrigin = ev.origin;
		} // pin to first host
		if (ev.origin !== hostOrigin) {
			return;
		}
		var msg = ev.data;
		if (!msg || msg.jsonrpc !== "2.0") {
			return;
		}

		if (msg.id !== undefined && pending[msg.id]) {
			const p = pending[msg.id];
			delete pending[msg.id];
			if (msg.error) {
				p.reject(msg.error);
			} else {
				p.resolve(msg.result);
			}
			return;
		}

		switch (msg.method) {
			case "ping":
				// A ping with an id expects a result back.
				if (msg.id !== undefined) {
					window.parent.postMessage({ jsonrpc: "2.0", id: msg.id, result: {} }, hostOrigin);
				}
				break;
			case "ui/notifications/tool-input":
				notify("tool-input", msg.params);
				break;
			case "ui/notifications/tool-result":
				notify("tool-result", msg.params);
				break;
			case "ui/resource-teardown":
				if (msg.id !== undefined) {
					window.parent.postMessage({ jsonrpc: "2.0", id: msg.id, result: {} }, hostOrigin);
				}
				teardown();
				break;
			default:
				break;
		}
	}

	var listeners = {};
	function notify(kind, params) {
		(listeners[kind] || []).forEach((fn) => {
			fn(params);
		});
	}

	// One handler, so a second init cannot leave two answering each message.
	var listening = false;
	function listen(on) {
		if (on === listening) {
			return;
		}
		listening = on;
		window[on ? "addEventListener" : "removeEventListener"]("message", onMessage);
	}

	// Reject pending requests, so none hangs forever.
	function teardown() {
		listen(false);
		var outstanding = pending;
		pending = {};
		Object.keys(outstanding).forEach((id) => {
			outstanding[id].reject({ code: -32000, message: "resource torn down" });
		});
	}

	window.__widgetBridge = {
		// init performs the MCP Apps handshake and resolves with the host
		// result (hostCapabilities, hostContext).
		init: () => {
			listen(true);
			return request("ui/initialize", {
				protocolVersion: PROTOCOL_VERSION,
				clientInfo: { name: "widget-kit", version: "1" },
				appCapabilities: { tools: { listChanged: false } },
			}).then((result) => {
				send("ui/notifications/initialized", {});
				return result;
			});
		},
		// callTool proxies tools/call to the host (the shell turns it into
		// the action POST with the binding token).
		callTool: (name, args) => request("tools/call", { name: name, arguments: args }),
		on: (kind, fn) => {
			listeners[kind] = listeners[kind] || [];
			listeners[kind].push(fn);
		},
	};
})();
