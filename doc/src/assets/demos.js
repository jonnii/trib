// A hidden tab shouldn't keep playing while another example is visible.
document.querySelector(".terminal")?.addEventListener("change", event => {
  for (const video of event.currentTarget.querySelectorAll("video")) video.pause();
});
