// Starts Swagger UI on the description that this service serves.
// This file is separate from index.html, so the page needs no inline script.
window.addEventListener("load", function () {
  window.ui = SwaggerUIBundle({
    url: "/openapi.json",
    dom_id: "#swagger-ui",
    deepLinking: true,
    // Do not send the description to a validator on the internet.
    validatorUrl: null,
    // Do not keep a key in the browser after the page closes.
    persistAuthorization: false,
    presets: [SwaggerUIBundle.presets.apis],
  });
});
