// The access token only lives 15 minutes, so coming back to the app after a
// while lands here even though the 30-day refresh token is still valid.
// Before showing the form, try to renew the session silently; if that works,
// go straight back to where the user was going.
(async () => {
  const showForm = () => document.documentElement.classList.remove("checking");
  // A failed login re-renders this page with a message: show it, don't retry.
  if (document.querySelector(".message.error")) {
    showForm();
    return;
  }
  try {
    const response = await fetch("/api/auth/refresh", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    });
    if (response.ok) {
      location.replace(document.getElementById("next").value || "/");
      return;
    }
  } catch {
    // network trouble: just show the form
  }
  showForm();
})();
