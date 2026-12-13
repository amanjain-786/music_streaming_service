const myId = Number(document.body.dataset.myId);
const rows = document.getElementById("userRows");
const usersMessage = document.getElementById("usersMessage");
const addForm = document.getElementById("addUserForm");
const addMessage = document.getElementById("addUserMessage");

let users = [];

async function loadUsers() {
  try {
    users = await api("GET", "/api/admin/users");
    render();
  } catch (err) {
    say(usersMessage, err.message);
  }
}

function render() {
  rows.textContent = "";
  for (const user of users) {
    const isMe = user.id === myId;
    const tr = document.createElement("tr");

    const name = document.createElement("td");
    name.textContent = user.username;
    if (isMe) {
      const you = document.createElement("span");
      you.className = "you";
      you.textContent = " (you)";
      name.append(you);
    }

    const role = document.createElement("td");
    role.append(pill(user.role, user.role === "admin" ? "admin" : ""));

    // The plan can be changed for anyone, yourself included (an admin gets
    // every feature whatever their plan).
    const plan = document.createElement("td");
    const planSelect = document.createElement("select");
    planSelect.className = "plan-select";
    planSelect.setAttribute("aria-label", "Plan for " + user.username);
    for (const value of ["free", "pro", "ultra"]) {
      planSelect.append(new Option(value[0].toUpperCase() + value.slice(1), value, false, value === user.plan));
    }
    planSelect.addEventListener("change", () => setPlan(user, planSelect.value));
    plan.append(planSelect);

    const status = document.createElement("td");
    status.append(pill(user.status, user.status));

    const added = document.createElement("td");
    added.textContent = new Date(user.created_at).toLocaleDateString();

    const actions = document.createElement("td");
    actions.className = "actions";
    if (!isMe) {
      // You can't pause, demote or remove yourself: that keeps at least one admin.
      actions.append(
        button(user.status === "active" ? "Pause" : "Resume", "secondary", () =>
          setStatus(user, user.status === "active" ? "paused" : "active"),
        ),
        button(user.role === "admin" ? "Make user" : "Make admin", "secondary", () =>
          setRole(user, user.role === "admin" ? "user" : "admin"),
        ),
        button("Reset password", "secondary", () => resetPassword(user)),
        button("Remove", "danger", () => removeUser(user)),
      );
    }
    tr.append(name, role, plan, status, added, actions);
    rows.append(tr);
  }
}

function pill(text, kind) {
  const span = document.createElement("span");
  span.className = "pill " + kind;
  span.textContent = text;
  return span;
}

function button(text, kind, onClick) {
  const b = document.createElement("button");
  b.type = "button";
  b.className = "small " + kind;
  b.textContent = text;
  b.addEventListener("click", async () => {
    b.disabled = true;
    try {
      await onClick();
    } finally {
      b.disabled = false;
    }
  });
  return b;
}

// Run an admin action, show the result, and reload the table.
async function act(promise, done) {
  try {
    await promise;
    say(usersMessage, done, "success");
  } catch (err) {
    say(usersMessage, err.message);
  }
  await loadUsers();
}

function setStatus(user, status) {
  return act(
    api("PATCH", "/api/admin/users/" + user.id, { status }),
    status === "paused"
      ? user.username + " is paused. Their open pages switch over on their next request."
      : user.username + " can play music again.",
  );
}

function setRole(user, role) {
  return act(
    api("PATCH", "/api/admin/users/" + user.id, { role }),
    user.username + " is now " + (role === "admin" ? "an admin." : "a regular user."),
  );
}

function setPlan(user, plan) {
  return act(
    api("PATCH", "/api/admin/users/" + user.id, { plan }),
    user.username + " is now on the " + plan + " plan. It applies to their next request.",
  );
}

function resetPassword(user) {
  const password = prompt("New password for " + user.username + " (at least 8 characters):");
  if (!password) return;
  return act(
    api("PUT", "/api/admin/users/" + user.id + "/password", { password }),
    "Password changed. " + user.username + " was signed out everywhere.",
  );
}

function removeUser(user) {
  if (!confirm("Remove " + user.username + "? Their playlists and history are deleted too. This can't be undone.")) {
    return;
  }
  return act(
    api("DELETE", "/api/admin/users/" + user.id),
    user.username + " was removed and signed out.",
  );
}

addForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const username = document.getElementById("newUsername").value.trim();
  try {
    await api("POST", "/api/admin/users", {
      username,
      password: document.getElementById("newUserPassword").value,
      role: document.getElementById("newUserRole").value,
      plan: document.getElementById("newUserPlan").value,
    });
    addForm.reset();
    say(addMessage, "Added " + username + ".", "success");
    await loadUsers();
  } catch (err) {
    say(addMessage, err.message);
  }
});

loadUsers();
