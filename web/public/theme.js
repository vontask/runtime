// Runs before the first paint. It is a separate file so the page works under a policy that forbids inline scripts.
(function () {
    let theme = null;

    try {
        theme = localStorage.getItem("runtime.theme");
    } catch {
        // Storage can be blocked. The system preference still applies.
    }

    if (theme !== "light" && theme !== "dark") {
        theme = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    }

    document.documentElement.dataset.theme = theme;
})();
