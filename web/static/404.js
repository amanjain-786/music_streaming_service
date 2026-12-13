// The 404 page's excuses. Kept in a file (not inline) so the Content-Security-Policy can forbid inline scripts.
const excuses = [
  "The page went on a world tour and forgot to tell us.",
  "Our DJ dropped the needle and it rolled under the couch.",
  "This page was a B-side. Nobody ever flipped the record.",
  "We looked everywhere. Even behind the subwoofer.",
  "It's not you, it's the playlist.",
  "This page is still in the studio, arguing about the final mix.",
  "The beat dropped. So did this page.",
  "This page left the band to pursue a solo career.",
  "Somebody hit shuffle on the internet and this is what came up.",
  "This URL is on airplane mode.",
  "We'd play it for you, but the vinyl is scratched. Listen to it skip.",
  "Error 404: tune not found. Have you tried humming it?",
];
const excuse = document.getElementById("excuse");
let last = -1;

function showExcuse() {
  let next;
  do {
    next = Math.floor(Math.random() * excuses.length);
  } while (next === last && excuses.length > 1);
  last = next;
  excuse.style.opacity = "0";
  setTimeout(() => {
    excuse.textContent = excuses[next];
    excuse.style.opacity = "1";
  }, 150);
}

showExcuse();
document.getElementById("anotherExcuse").addEventListener("click", showExcuse);
