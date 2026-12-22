"use strict";
const statusText = document.getElementById("update-status");
const toggle = document.getElementById("update-toggle");
if (location.origin === "http://127.0.0.1:11911" && sessionStorage.id) {
  const refresh = async (enabled) => {
    toggle.disabled = true;
    try {
      const response = await fetch("/api/updates", {
        method: "POST",
        headers: {
          "X-11Deploy": "1",
          Authorization: "Bearer " + sessionStorage.id,
        },
        body: new URLSearchParams(enabled === undefined ? {} : { enabled }),
      });
      if (!response.ok)
        throw Error(
          response.status === 403
            ? "Approve your browser in the terminal, then reload this page."
            : response.status === 401
              ? "Reconnect your browser to manage updates."
              : "Could not load or change update settings.",
        );
      const data = await response.json();
      statusText.textContent =
        "Version " +
        data.version +
        " · " +
        (data.configured
          ? data.enabled
            ? "Automatic updates allowed"
            : "Automatic updates paused"
          : "Signed updates are not configured on this host.");
      toggle.hidden = !data.configured;
      toggle.textContent = data.enabled
        ? "Pause automatic updates"
        : "Resume automatic updates";
      toggle.onclick = () => refresh(!data.enabled);
    } catch (err) {
      statusText.textContent = err.message;
    } finally {
      toggle.disabled = false;
    }
  };
  refresh();
}
