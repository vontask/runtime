# __TITLE__ dashboard part

A scaffolded Runtime plugin with a dashboard part and no backend. The part uses the private experimental dashboard SDK
bundled as `dashboard/runtime-extension.js` and requests `instance.read` to list instances through the bridge.

Edit `dashboard/app.js` and `dashboard/styles.css`, then pack the directory from the package root:

```sh
runtime extension pack . --file __PACKAGE_NAME__.vrpkg
```

Package files are not secret. Never place credentials or patient data in the dashboard files.
