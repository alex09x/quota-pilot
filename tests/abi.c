/* Quota Pilot
 * Copyright (c) 2026 Alexander Panasenko
 * Contact: alex@prod.codes
 * Author: https://prod.codes/about/
 * Project: https://github.com/alex09x/quota-pilot
 */
#include "quota-pilot.h"
#include <assert.h>
#include <dlfcn.h>
#include <stdio.h>
#include <string.h>
#include <time.h>

static cliproxy_plugin_api api;
static void call(char *method, const char *json, const char *expected) {
    cliproxy_buffer out = {0};
    assert(api.call(method, (uint8_t *)json, strlen(json), &out) == 0);
    assert(out.ptr && out.len > 0 && out.len < 1024 * 1024);
    char *s = malloc(out.len + 1);
    assert(s);
    memcpy(s, out.ptr, out.len); s[out.len] = 0;
    if (!strstr(s, expected)) { fprintf(stderr, "%s expected %s; received %.300s\n", method, expected, s); abort(); }
    free(s); api.free_buffer(out.ptr, out.len);
}
int main(int argc, char **argv) {
    assert(argc == 2);
    void *lib = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!lib) { fprintf(stderr, "%s\n", dlerror()); return 1; }
    int (*init)(cliproxy_host_api *, cliproxy_plugin_api *) = dlsym(lib, "cliproxy_plugin_init");
    assert(init);
    cliproxy_host_api host = {0};
    assert(init(&host, &api) != 0);
    host.abi_version = 1;
    assert(init(&host, NULL) != 0);
    assert(init(&host, &api) == 0 && api.abi_version == 1);
    assert(api.call && api.free_buffer && api.shutdown);
    call("plugin.register", "{}", "\"schema_version\":12");
    call("plugin.reconfigure", "{\"config_yaml\":\"ZW5hYmxlZDogdHJ1ZQpwcmlvcml0eTogMQphY2NvdW50X3ByaW9yaXRpZXM6IHt9CnJlc2VydmU6IDAK\"}", "\"ok\":true");
    const char *pick = "{\"Provider\":\"codex\",\"Model\":\"synthetic\",\"Candidates\":["
                       "{\"ID\":\"first\",\"Provider\":\"codex\"},{\"ID\":\"second\",\"Provider\":\"codex\"}]}";
    call("scheduler.pick", pick, "\"Handled\":false");
    time_t now = time(NULL); struct tm tm; gmtime_r(&now, &tm);
    char date[32], body[2048]; strftime(date, sizeof date, "%Y-%m-%dT%H:%M:%SZ", &tm);
    const char *list_pick = "{\"Provider\":\"\",\"Providers\":[\"codex\"],\"Model\":\"synthetic\",\"Candidates\":["
                            "{\"ID\":\"first\",\"Provider\":\"codex\"},{\"ID\":\"second\",\"Provider\":\"codex\"}]}";
    /* The nearer reset loses the close pair and wins the wide pair. */
    const int used[2][2] = {{33, 4}, {70, 10}};
    const int seconds[2][2] = {{577152, 581436}, {43200, 432000}};
    for (int pair = 0; pair < 2; ++pair) {
        for (int i = 0; i < 2; ++i) {
            snprintf(body, sizeof body,
              "{\"Provider\":\"codex\",\"AuthID\":\"%s\",\"Model\":\"synthetic\",\"RequestedAt\":\"%s\",\"ResponseHeaders\":{"
              "\"X-Codex-Active-Limit\":[\"premium\"],"
              "\"X-Codex-Primary-Used-Percent\":[\"%d\"],\"X-Codex-Primary-Window-Minutes\":[\"10080\"],"
              "\"X-Codex-Primary-Reset-At\":[\"%lld\"],\"X-Codex-Secondary-Window-Minutes\":[\"0\"]}}",
              i ? "second" : "first", date, used[pair][i], (long long)now + seconds[pair][i]);
            call("usage.handle", body, "\"ok\":true");
        }
        const char *winner = pair ? "\"AuthID\":\"first\"" : "\"AuthID\":\"second\"";
        for (int i = 0; i < 15; ++i) {
            call("scheduler.pick", pick, winner);
            call("scheduler.pick", list_pick, winner);
        }
    }
    puts("PASS cold start, two premium weekly-only accounts, higher weekly rate");
    puts("PASS empty Provider and single-entry Providers");
    call("scheduler.pick", "{\"Provider\":\"codex\",\"Candidates\":[]}", "\"Reject\":true");
    call("scheduler.pick", "{\"Provider\":\"codex\",\"Candidates\":[{\"ID\":\"disabled\",\"Provider\":\"codex\",\"Status\":\"disabled\"},{\"ID\":\"new\",\"Provider\":\"codex\"}]}", "\"ExcludeCandidates\":[\"disabled\"]");
    call("management.register", "{\"BasePath\":\"/v0/management\",\"ResourceBasePath\":\"/v0/resource/plugins/custom\"}", "\"Menu\":\"Quota Pilot\"");
    call("management.handle", "{\"Method\":\"GET\",\"Path\":\"/v0/management/quota-pilot/state\"}", "\"StatusCode\":200");
    call("management.handle", "{\"Method\":\"GET\",\"Path\":\"/v0/resource/plugins/custom/dashboard\"}", "\"StatusCode\":200");
    call("scheduler.pick", "{", "\"ok\":false");
    call("unknown", "{}", "\"ok\":false");
    cliproxy_buffer out = {0}; assert(api.call(NULL, NULL, 0, &out) != 0 && !out.ptr);
    assert(api.call("scheduler.pick", NULL, 1, &out) != 0);
    assert(api.call("scheduler.pick", NULL, 0, NULL) != 0);
    api.free_buffer(NULL, 0);
    call("scheduler.pick", "{\"Provider\":\"codex\",\"Model\":\"synthetic-api\",\"Candidates\":[{\"ID\":\"synthetic-api\",\"Provider\":\"codex\",\"Attributes\":{\"qp_budget_kind\":\"api\",\"qp_budget_usd\":\"200\",\"qp_balance_usd\":\"199.91\",\"qp_reset_at\":\"\",\"qp_eligible\":\"true\"}}]}", "\"AuthID\":\"synthetic-api\"");
    call("scheduler.pick", "{\"Provider\":\"claude\",\"Candidates\":[{\"ID\":\"synthetic-zero\",\"Provider\":\"claude\",\"Attributes\":{\"qp_budget_kind\":\"api\",\"qp_budget_usd\":\"200\",\"qp_balance_usd\":\"0\",\"qp_reset_at\":\"\",\"qp_eligible\":\"true\"}}]}", "\"Reject\":true");
    call("plugin.quiesce", "{}", "\"ok\":true");
    api.shutdown(); api.shutdown();
    call("plugin.register", "{}", "\"ok\":false");
    /* Go shared runtimes remain loaded until process exit. */
    puts("PASS synthetic native ABI: init, config, usage, routing, management, errors, free, shutdown");
    return 0;
}
