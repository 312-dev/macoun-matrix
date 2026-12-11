/*
 * framework-check.m - run macoun-relay's two Apple framework paths once and
 * report what happened, without printing any generated value.
 *
 *   1. macoun_nac_probe: offline check that AAAbsintheContext has the selector
 *      shape the relay needs.
 *   2. nac_generate_validation_data: the full NAC flow. It fetches Apple's
 *      validation certificate and posts the session request to
 *      identity.ess.apple.com, as any Mac does at boot. No Apple ID is used and
 *      nothing is registered.
 *   3. macoun_anisette_json: AOSKit anisette for DSID -2 (machine level).
 *
 * Output is return codes, error text, the validation data length and the
 * anisette header names with their value lengths, so it is safe in a public
 * CI log. Pass "probe-only" to skip step 2 (no network).
 *
 * Build (from the repository root):
 *   R=tools/macoun-relay
 *   clang -fobjc-arc -DNAC_NO_MAIN -I$R/nac-validation/src -I$R/tools/nac-relay \
 *     tools/user-build/framework-check.m $R/nac-validation/src/validation_data.m \
 *     $R/tools/nac-relay/macoun_ext.m -framework Foundation -o framework-check
 *
 * Licensed under the GNU AGPL v3 or later, like the relay sources it links
 * (tools/macoun-relay/LICENSE).
 */
#import <Foundation/Foundation.h>
#include <string.h>
#include <unistd.h>
#include "validation_data.h"
#include "macoun_ext.h"

int main(int argc, char **argv) {
    @autoreleasepool {
        NSProcessInfo *pi = [NSProcessInfo processInfo];
        printf("os=%s\n", pi.operatingSystemVersionString.UTF8String);

        char *err = NULL;
        int r = macoun_nac_probe(&err);
        printf("nac_probe rc=%d err=%s\n", r, err ? err : "-");

        if (argc < 2 || strcmp(argv[1], "probe-only") != 0) {
            uint8_t *buf = NULL;
            size_t len = 0;
            err = NULL;
            NSDate *t = [NSDate date];
            r = nac_generate_validation_data(&buf, &len, &err);
            printf("nac_generate rc=%d len=%zu secs=%.2f err=%s\n", r, len,
                   -[t timeIntervalSinceNow], err ? err : "-");
            free(buf);
        }

        char *json = NULL;
        err = NULL;
        r = macoun_anisette_json(&json, &err);
        printf("anisette rc=%d err=%s\n", r, err ? err : "-");
        if (json) {
            NSData *d = [NSData dataWithBytes:json length:strlen(json)];
            NSDictionary *h = [NSJSONSerialization JSONObjectWithData:d options:0 error:nil];
            for (NSString *k in [h.allKeys sortedArrayUsingSelector:@selector(compare:)])
                printf("  header %s len=%lu\n", k.UTF8String, (unsigned long)[h[k] length]);
            free(json);
        }
    }
    return 0;
}
