// Independent check of PDF signatures with the European Commission's DSS
// library, for Hearth's signing tests. Runs inside the hearth-dss-test image
// (see Dockerfile and validate.sh).
//
// Usage: java Validate <out-dir> <file.pdf> <anchor.pem|der> [<anchor>...]
//
// Why it is shaped this way:
// - Trust comes ONLY from the anchors given on the command line: no EU trusted
//   lists, no system trust store. The certificate verifier gets no CRL, OCSP or
//   AIA source at all, so DSS can use only the revocation data and
//   certificates embedded in the PDF. The container also runs without a
//   network, so nothing can be fetched even by accident.
// - The default DSS validation policy is used unchanged, so the verdict is
//   what DSS itself would say for that trust setup.
// - The reports are written with DSS's own XML marshalling (simple, detailed,
//   ETSI TS 119 102-2) so they can be compared with other DSS-based tools, and
//   a small JSON summary is added for tests to read without an XML parser.
import eu.europa.esig.dss.enumerations.Indication;
import eu.europa.esig.dss.enumerations.SubIndication;
import eu.europa.esig.dss.model.DSSDocument;
import eu.europa.esig.dss.model.FileDocument;
import eu.europa.esig.dss.model.x509.CertificateToken;
import eu.europa.esig.dss.simplereport.SimpleReport;
import eu.europa.esig.dss.spi.DSSUtils;
import eu.europa.esig.dss.spi.validation.CommonCertificateVerifier;
import eu.europa.esig.dss.spi.x509.CommonTrustedCertificateSource;
import eu.europa.esig.dss.validation.SignedDocumentValidator;
import eu.europa.esig.dss.validation.reports.Reports;

import java.io.File;
import java.io.FileInputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Date;
import java.util.List;

public class Validate {

    public static void main(String[] args) throws Exception {
        if (args.length < 3) {
            System.err.println("usage: Validate <out-dir> <file.pdf> <anchor.pem|der> [<anchor>...]");
            System.exit(2);
        }
        Path out = Path.of(args[0]);
        Files.createDirectories(out);
        DSSDocument pdf = new FileDocument(new File(args[1]));

        // Trust anchors: each file may hold one PEM or DER certificate.
        CommonTrustedCertificateSource trusted = new CommonTrustedCertificateSource();
        for (int i = 2; i < args.length; i++) {
            try (InputStream in = new FileInputStream(args[i])) {
                CertificateToken anchor = DSSUtils.loadCertificate(in);
                trusted.addCertificate(anchor);
                System.err.println("anchor: " + anchor.getSubject().getRFC2253());
            }
        }

        // Offline verifier: explicitly no online revocation or AIA sources.
        CommonCertificateVerifier verifier = new CommonCertificateVerifier();
        verifier.setTrustedCertSources(trusted);
        verifier.setCrlSource(null);
        verifier.setOcspSource(null);
        verifier.setAIASource(null);

        SignedDocumentValidator validator = SignedDocumentValidator.fromDocument(pdf);
        validator.setCertificateVerifier(verifier);
        Reports reports = validator.validateDocument(); // default policy

        write(out.resolve("simple-report.xml"), reports.getXmlSimpleReport());
        write(out.resolve("detailed-report.xml"), reports.getXmlDetailedReport());
        String etsi = reports.getXmlValidationReport();
        if (etsi != null) {
            write(out.resolve("etsi-validation-report.xml"), etsi);
        }
        String summary = summary(reports.getSimpleReport());
        write(out.resolve("summary.json"), summary);
        System.out.print(summary);
    }

    // JSON summary built by hand: the fields are few and flat, and a JSON
    // library would be one more dependency for no gain.
    static String summary(SimpleReport r) {
        List<String> items = new ArrayList<>();
        for (String id : r.getSignatureIdList()) {
            items.add(entry("signature", id, r.getSignedBy(id),
                    r.getSignatureFormat(id) == null ? null : r.getSignatureFormat(id).toString(),
                    r.getIndication(id), r.getSubIndication(id), r.getBestSignatureTime(id)));
        }
        for (String id : r.getTimestampIdList()) {
            items.add(entry("timestamp", id, r.getProducedBy(id), null,
                    r.getIndication(id), r.getSubIndication(id), r.getProductionTime(id)));
        }
        return "{\n"
                + "  \"signatures_count\": " + r.getSignaturesCount() + ",\n"
                + "  \"valid_signatures_count\": " + r.getValidSignaturesCount() + ",\n"
                + "  \"timestamps_count\": " + r.getTimestampIdList().size() + ",\n"
                + "  \"items\": [\n" + String.join(",\n", items) + "\n  ]\n}\n";
    }

    static String entry(String kind, String id, String by, String format,
                        Indication ind, SubIndication sub, Date time) {
        return "    {\"kind\": " + q(kind)
                + ", \"id\": " + q(id)
                + ", \"signed_by\": " + q(by)
                + ", \"format\": " + q(format)
                + ", \"indication\": " + q(ind == null ? null : ind.name())
                + ", \"sub_indication\": " + q(sub == null ? null : sub.name())
                + ", \"best_signature_time\": " + q(time == null ? null : Instant.ofEpochMilli(time.getTime()).toString())
                + "}";
    }

    static String q(String s) {
        if (s == null) {
            return "null";
        }
        StringBuilder b = new StringBuilder("\"");
        for (char c : s.toCharArray()) {
            switch (c) {
                case '"' -> b.append("\\\"");
                case '\\' -> b.append("\\\\");
                default -> {
                    if (c < 0x20) {
                        b.append(String.format("\\u%04x", (int) c));
                    } else {
                        b.append(c);
                    }
                }
            }
        }
        return b.append('"').toString();
    }

    static void write(Path p, String s) throws Exception {
        Files.writeString(p, s, StandardCharsets.UTF_8);
    }
}
