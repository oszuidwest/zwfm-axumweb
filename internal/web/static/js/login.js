"use strict";
{
  const { color, problem } = document.body.dataset;
  Axum.brand({ color });
  const text = Axum.TEXTS[Axum.language]["login." + problem];
  document.getElementById("problem").textContent = text || "";
  document.getElementById("problem").hidden = !text;
}
