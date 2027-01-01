// Runs before the first paint, beside theme.js. It is a separate file so the page works under a policy that forbids
// inline scripts. The installed branding names the tab and chooses the icon before the application mounts.
(function () {
    function apply(branding) {
        var link = document.querySelector('link[rel="icon"]');

        if (link === null) {
            link = document.createElement("link");
            link.rel = "icon";
            document.head.appendChild(link);
        }

        if (branding && branding.favicon && branding.favicon.url) {
            link.href = branding.favicon.url;
            link.type = branding.favicon.contentType || "image/svg+xml";
        } else {
            link.href = "/mark.svg";
            link.type = "image/svg+xml";
        }

        if (branding && branding.applicationName) {
            document.title = branding.applicationName;
        } else if (document.title === "") {
            document.title = "Vontask Runtime";
        }
    }

    window.__RUNTIME_BRANDING_READY__ = fetch("/api/v1/branding", {
        headers: {Accept: "application/json"},
        credentials: "same-origin",
    })
        .then(function (response) {
            return response.ok ? response.json() : null;
        })
        .then(function (branding) {
            if (branding !== null) {
                window.__RUNTIME_BRANDING__ = branding;
            }

            apply(branding);

            return branding;
        })
        .catch(function () {
            apply(null);

            return null;
        });
})();
