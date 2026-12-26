using System;
using System.Collections.Generic;
using System.Formats.Asn1;
using System.IO;
using System.Reflection.PortableExecutable;
using System.Security.Cryptography;
using System.Security.Cryptography.Pkcs;
using System.Security.Cryptography.X509Certificates;

namespace HarmonyOffline
{
    // Narrow verifier for conventional, single-signature PE images produced
    // by this project. A pinned public certificate identifies the developer.
    // No Windows trust provider, certificate store or network is involved.
    public static class ReleaseCheck
    {
        // FRAME 0.5.0 public release/verification-record.txt, Windows section.
        const string PublisherPin = "e1b2310b78ba69f1d557e58c57caab9a545f71e361c504e9f332a69bf8a2945c";
        const string Sha256 = "2.16.840.1.101.3.4.2.1";
        const string SpcIndirect = "1.3.6.1.4.1.311.2.1.4";
        const string SpcPeImage = "1.3.6.1.4.1.311.2.1.15";
        const string Rfc3161 = "1.3.6.1.4.1.311.3.3.1";
        const string CmsTimestamp = "1.2.840.113549.1.9.16.2.14";

        static void Require(bool ok, string reason)
        {
            if (!ok) throw new InvalidDataException(reason);
        }

        static string Hex(byte[] bytes) => Convert.ToHexString(bytes).ToLowerInvariant();
        static string Fingerprint(X509Certificate2 cert) => Hex(SHA256.HashData(cert.RawData));

        // File offsets come from PEReader and the PE32/PE32+ optional-header layouts.
        // Require contiguous on-disk sections, so hashing in raw file order also
        // covers every byte of any overlay preceding the certificate table.
        sealed class Image
        {
            public readonly byte[] Bytes;
            public readonly int Checksum, Directory, Table;
            public readonly string Kind;

            public Image(string path, bool signed)
            {
                using var source = File.OpenRead(path);
                Require(source.Length >= 256 && source.Length <= 512 * 1024 * 1024,
                    "File outside the supported PE size range.");
                Bytes = new byte[(int)source.Length];
                source.ReadExactly(Bytes);
                using var pe = new PEReader(new MemoryStream(Bytes, writable: false));
                var headers = pe.PEHeaders;
                var h = headers.PEHeader ?? throw new InvalidDataException("Missing PE header.");
                Kind = h.Magic.ToString();
                Require(h.Magic == PEMagic.PE32 || h.Magic == PEMagic.PE32Plus, "Unsupported PE format.");
                Checksum = checked(headers.PEHeaderStartOffset + 64);
                Directory = checked(headers.PEHeaderStartOffset + (h.Magic == PEMagic.PE32 ? 96 : 112) + 8 * 4);
                Require(h.NumberOfRvaAndSizes >= 5 && Directory + 8 <= h.SizeOfHeaders &&
                    h.SizeOfHeaders <= Bytes.Length, "Missing or invalid certificate data directory.");
                var cert = h.CertificateTableDirectory;
                Table = signed ? cert.RelativeVirtualAddress : Bytes.Length;
                if (signed)
                    Require(Table >= h.SizeOfHeaders && Table % 8 == 0 && cert.Size >= 8 &&
                        cert.Size % 8 == 0 && cert.Size == Bytes.Length - Table,
                        "Expected an aligned certificate table at the end of the signed EXE.");
                else
                    Require(cert.RelativeVirtualAddress == 0 && cert.Size == 0,
                        "The baseline must be the original unsigned EXE.");
                var sections = new List<SectionHeader>();
                foreach (var s in headers.SectionHeaders)
                    if (s.SizeOfRawData != 0) sections.Add(s);
                sections.Sort((a,b) => a.PointerToRawData.CompareTo(b.PointerToRawData));
                int next = h.SizeOfHeaders;
                foreach (var s in sections)
                {
                    Require(s.PointerToRawData == next && s.SizeOfRawData > 0 && s.SizeOfRawData <= Table - next,
                        "Unsupported section gap, overlap or invalid PE section.");
                    next += s.SizeOfRawData;
                }
                Require(sections.Count > 0, "Missing PE sections.");
            }

            public byte[] Digest()
            {
                using var hash = IncrementalHash.CreateHash(HashAlgorithmName.SHA256);
                hash.AppendData(Bytes, 0, Checksum);
                hash.AppendData(Bytes, Checksum + 4, Directory - Checksum - 4);
                hash.AppendData(Bytes, Directory + 8, Table - Directory - 8);
                return hash.GetHashAndReset();
            }

            public SignedCms Decode()
            {
                int length = BitConverter.ToInt32(Bytes, Table);
                Require(length > 8 && length <= Bytes.Length - Table && Bytes.Length - Table - length < 8 &&
                    BitConverter.ToUInt16(Bytes, Table + 4) == 0x0200 &&
                    BitConverter.ToUInt16(Bytes, Table + 6) == 0x0002, "Expected one WIN_CERTIFICATE PKCS#7 record.");
                var data = Bytes.AsMemory(Table + 8, length - 8);
                var blob = new AsnReader(data, AsnEncodingRules.DER).ReadEncodedValue();
                int end = Table + 8 + blob.Length;
                Require(Bytes.Length - end < 8 && AllZero(Bytes.AsSpan(end)), "Unexpected certificate padding or extra records.");
                var cms = new SignedCms();
                cms.Decode(blob.Span);
                Require(!cms.Detached && cms.ContentInfo.ContentType.Value == SpcIndirect &&
                    cms.SignerInfos.Count == 1, "Expected one embedded Authenticode signature.");
                return cms;
            }

            static bool AllZero(ReadOnlySpan<byte> bytes)
            {
                foreach (byte value in bytes) if (value != 0) return false;
                return true;
            }

            public void Compare(Image original)
            {
                int n = original.Bytes.Length;
                Require(Checksum == original.Checksum && Directory == original.Directory &&
                    Table >= n && Table - n < 8 && AllZero(Bytes.AsSpan(n, Table - n)),
                    "Signed and unsigned PE layouts differ beyond certificate alignment.");
                // Compare the bytes themselves. The signing tool can update only
                // the checksum, security directory, zero padding and certificate.
                bool Same(int start, int end) => Bytes.AsSpan(start, end - start)
                    .SequenceEqual(original.Bytes.AsSpan(start, end - start));
                Require(Same(0, Checksum) && Same(Checksum + 4, Directory) && Same(Directory + 8, n),
                    "Signed image differs from the unsigned baseline outside signing fields.");
            }
        }

        static byte[] ExpectedImageDigest(byte[] content)
        {
            var raw = new AsnReader(content, AsnEncodingRules.DER);
            var indirect = raw.ReadSequence();
            raw.ThrowIfNotEmpty();
            var image = indirect.ReadSequence();
            Require(image.ReadObjectIdentifier() == SpcPeImage, "Signed data is not a PE image.");
            if (image.HasData) image.ReadEncodedValue();
            image.ThrowIfNotEmpty();
            var digest = indirect.ReadSequence();
            indirect.ThrowIfNotEmpty();
            var algorithm = digest.ReadSequence();
            Require(algorithm.ReadObjectIdentifier() == Sha256, "Expected a SHA-256 PE digest.");
            if (algorithm.HasData) algorithm.ReadNull();
            algorithm.ThrowIfNotEmpty();
            byte[] value = digest.ReadOctetString();
            digest.ThrowIfNotEmpty();
            return value;
        }

        static DateTimeOffset Timestamp(SignerInfo signer, out X509Certificate2 tsa)
        {
            var attributes = signer.UnsignedAttributes;
            Require(attributes.Count == 1 && attributes[0].Values.Count == 1 &&
                (attributes[0].Oid.Value == Rfc3161 || attributes[0].Oid.Value == CmsTimestamp),
                "Expected exactly one RFC 3161 timestamp and no further unsigned attributes.");
            var raw = attributes[0].Values[0].RawData;
            Require(Rfc3161TimestampToken.TryDecode(raw, out var token, out int read) && read == raw.Length,
                "Could not parse RFC 3161 token.");
            Require(token.TokenInfo.HashAlgorithmId.Value == Sha256, "Expected a SHA-256 timestamp imprint.");
            // Verify the token's signature and binding to the primary signature.
            // This API performs no chain trust or online revocation checks.
            Require(token.VerifySignatureForSignerInfo(signer, out tsa),
                "Timestamp signature or message imprint does not match.");
            return token.TokenInfo.Timestamp;
        }

        public static Dictionary<string, object> Verify(string signedPath, string unsignedPath)
        {
            var image = new Image(signedPath, true);
            var cms = image.Decode();
            var signer = cms.SignerInfos[0];
            Require(signer.DigestAlgorithm.Value == Sha256, "Expected a SHA-256 Authenticode signature.");
            var cert = signer.Certificate ?? throw new InvalidDataException("Developer certificate missing from CMS.");
            Require(Fingerprint(cert) == PublisherPin, "Unexpected developer certificate.");
            signer.CheckSignature(verifySignatureOnly: true);
            var digest = image.Digest();
            Require(digest.AsSpan().SequenceEqual(ExpectedImageDigest(cms.ContentInfo.Content)),
                "Authenticode digest does not match the executable image.");
            var time = Timestamp(signer, out var tsa);
            Require(time.UtcDateTime >= cert.NotBefore.ToUniversalTime() && time.UtcDateTime <= cert.NotAfter.ToUniversalTime(),
                "Timestamp is outside the developer certificate validity period.");
            var baseline = string.IsNullOrEmpty(unsignedPath) ? null : new Image(unsignedPath, false);
            if (baseline != null) image.Compare(baseline);
            return new Dictionary<string, object> {
                ["result"] = "PASS", ["file"] = Path.GetFileName(signedPath), ["format"] = image.Kind,
                ["fileSHA256"] = Hex(SHA256.HashData(image.Bytes)), ["authenticodeImageSHA256"] = Hex(digest),
                ["signer"] = cert.Subject, ["signerCertificateSHA256"] = Fingerprint(cert),
                ["signatureVerified"] = true, ["timestampVerified"] = true, ["timestampUTC"] = time.UtcDateTime.ToString("O"),
                ["timestampSigner"] = tsa.Subject, ["timestampCertificateSHA256"] = Fingerprint(tsa),
                ["comparedUnsignedBuild"] = baseline != null,
                ["unsignedSHA256"] = baseline == null ? null : Hex(SHA256.HashData(baseline.Bytes)),
                ["chainTrust"] = "Not evaluated (offline certificate pin and signature checks only)"
            };
        }
    }
}
