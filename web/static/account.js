const passwordForm = document.getElementById("passwordForm");
const passwordMessage = document.getElementById("passwordMessage");

passwordForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const current = document.getElementById("currentPassword").value;
  const next = document.getElementById("newPassword").value;
  const repeat = document.getElementById("repeatPassword").value;
  if (next !== repeat) {
    say(passwordMessage, "The new passwords don't match.");
    return;
  }
  const button = passwordForm.querySelector("button");
  button.disabled = true;
  try {
    await api("PUT", "/api/account/password", {
      current_password: current,
      new_password: next,
    });
    passwordForm.reset();
    say(passwordMessage, "Password changed. Other devices have been signed out.", "success");
  } catch (err) {
    say(passwordMessage, err.message);
  } finally {
    button.disabled = false;
  }
});

document.getElementById("logoutEverywhere").addEventListener("click", async () => {
  if (!confirm("Sign out on every device, including this one?")) return;
  try {
    await api("POST", "/api/account/logout-all");
  } finally {
    location.href = "/login";
  }
});
