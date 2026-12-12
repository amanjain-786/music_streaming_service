// Shared by the account and admin pages: JSON API calls that survive an
// expired access token (refresh once on 401, then retry), and small helpers.

async function refreshSession() {
  try {
    const response = await fetch("/api/auth/refresh", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    });
    return response.ok;
  } catch {
    return false;
  }
}

// api("POST", "/api/admin/users", {...}) -> parsed JSON, or null for 204.
// Throws an Error carrying the server's message on any other failure.
async function api(method, url, body) {
  const send = () =>
    fetch(url, {
      method,
      credentials: "same-origin",
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  let response = await send();
  if (response.status === 401 && (await refreshSession())) response = await send();
  if (response.status === 401) {
    location.href = "/login?next=" + encodeURIComponent(location.pathname);
    throw new Error("Signed out");
  }
  if (!response.ok) {
    throw new Error((await response.text()).trim() || "Request failed (" + response.status + ")");
  }
  return response.status === 204 ? null : response.json();
}

// Show a message in a <p class="message"> element.
function say(element, text, kind = "error") {
  element.textContent = text;
  element.className = "message " + kind;
  element.hidden = !text;
}
