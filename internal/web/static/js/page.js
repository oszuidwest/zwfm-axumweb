"use strict";
/* For the pages that the program fills in itself: the login and the management page. */
{
  const format = new Intl.DateTimeFormat(Axum.language, { dateStyle: "medium", timeStyle: "short" });
  for (const e of document.querySelectorAll("time")) e.textContent = format.format(new Date(e.dateTime));

  /* The login page shows up in a browser where nobody is logged in any more, and the console page tells when
     no manager is. A management page in that browser then loads again, which brings it to where it may be. */
  const tabs = new BroadcastChannel("axumweb");
  if (document.body.classList.contains("login")) tabs.postMessage("login");
  else tabs.onmessage = () => location.reload();
}
