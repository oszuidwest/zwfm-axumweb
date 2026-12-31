"use strict";
{
  const { color, problem } = document.body.dataset;
  Axum.brand({ color });
  const e = document.getElementById("problem");
  e.textContent = problem && Axum.sentence("login", problem);
  e.hidden = !problem;
}
