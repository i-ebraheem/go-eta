package messages

// What to do about the signature codes. The codes and their meanings are
// ITIDA's.
const (
	supplierAr = " راجع مورّد البرنامج."
	supplierEn = " Ask your software supplier."
	issuerAr   = " راجع الجهة المصدرة لشهادة التوقيع الإلكتروني."
	issuerEn   = " Contact the company that issued your signing certificate."
)

func software(ar, en string) text { return text{ar + supplierAr, en + supplierEn} }

func certificate(ar, en string) text { return text{ar + issuerAr, en + issuerEn} }

// notBES is a signature format other than the one accepted.
func notBES(name string) text {
	return software("التوقيع بصيغة "+name+" غير مسموح به، والمقبول هو CAdES-BES فقط.",
		"A "+name+" signature is not allowed, only CAdES-BES.")
}

// revocationService is a failure on the validator's side.
var revocationService = text{
	"تعذّر على جهة التحقق فحص إلغاء الشهادة (OCSP) لمشكلة لديها. أعد الإرسال لاحقًا، وإن استمرت المشكلة فراجع الجهة المصدرة للشهادة.",
	"The validator could not check revocation (OCSP) because of a problem on its side. Send again later; if it persists, contact the certificate's issuer.",
}

func signature(code string) (text, bool) {
	switch code {
	case "4040":
		return software("التوقيع الإلكتروني ليس بصيغة CAdES صحيحة.", "The signature is not a valid CAdES signature."), true
	case "4041":
		return software("تعذّرت قراءة خصائص التوقيع الإلكتروني أو التحقق منها.", "The signature's CAdES attributes could not be read or validated."), true
	case "4042", "4043":
		return software("فشل التحقق من سلامة التوقيع: التوقيع لا يطابق شهادة الموقّع.",
			"Signature integrity failed: it does not verify with the signer's public key."), true
	case "4044":
		return software("التوقيع لا يحتوي على وقت التوقيع.", "The signature has no signing time."), true
	case "4045":
		return software("شهادة الموقّع لا تطابق الشهادة المذكورة داخل التوقيع.", "The signer certificate does not match the one the signature names."), true
	case "4046":
		return software("تعذّرت قراءة بيان شهادة الموقّع (SigningCertificateV2) داخل التوقيع.", "The SigningCertificateV2 attribute could not be read."), true
	case "4048":
		return software("التوقيع لا يحتوي على بصمة المستند.", "The signature has no message digest attribute."), true
	case "4049":
		return software("تعذّرت قراءة التوقيع الإلكتروني.", "The signature could not be read."), true
	case "4062":
		return software("يجب أن يكون التوقيع منفصلًا عن المستند، ولا يجوز أن يتضمن محتواه.", "The signature must be detached: it may not hold the signed content."), true
	case "4065":
		return notBES("CAdES-T"), true
	case "4066":
		return notBES("CAdES-C"), true
	case "4067":
		return notBES("CAdES-X Type 1"), true
	case "4068":
		return notBES("CAdES-X Type 2"), true
	case "4069":
		return notBES("CAdES-X Long"), true
	case "4070":
		return notBES("CAdES-XL Type 1"), true
	case "4071":
		return notBES("CAdES-XL Type 2"), true
	case "4072", "4073", "4074", "4075", "4076", "4077", "4078", "4079":
		return notBES("CMS"), true
	case "4101", "4102", "4103", "4104", "4105", "4106", "4107", "4108":
		return revocationService, true
	case "4151":
		return certificate("شهادة التوقيع موقّعة ذاتيًا وغير مقبولة. استخدم شهادة صادرة من جهة معتمدة في مصر.",
			"The certificate is self-signed. Use one from a licensed Egyptian issuer."), true
	case "4152":
		return certificate("لم تكن شهادة التوقيع قد بدأت صلاحيتها وقت التوقيع. تأكد من ضبط تاريخ الجهاز ووقته.",
			"The certificate was not yet valid when signing. Check the computer's date and time."), true
	case "4153":
		return text{"تعذّر التأكد من أن شهادة التوقيع غير ملغاة. أعد الإرسال لاحقًا، وإن استمرت المشكلة فراجع الجهة المصدرة لشهادة التوقيع الإلكتروني.",
			"Whether the certificate is revoked could not be checked. Send again later; if it persists, contact the company that issued it."}, true
	case "4154":
		return certificate("شهادة التوقيع لا تنتهي إلى جهة التصديق المصرية الرئيسية (Egypt Root CA).",
			"The certificate's chain does not reach the Egypt Root CA."), true
	case "4155":
		return certificate("شهادات الجهات المصدرة لشهادة التوقيع غير موجودة.", "Certificates of the certificate's issuers are missing."), true
	case "4156", "4157":
		return certificate("شهادة التوقيع ملغاة ولا يمكن استخدامها. احصل على شهادة جديدة.",
			"The certificate has been revoked. Get a new one."), true
	case "4158":
		return certificate("تعذّر التحقق من تسلسل الجهات المصدرة لشهادة التوقيع.", "The certificate's chain could not be built."), true
	case "4159":
		return certificate("انتهت صلاحية شهادة التوقيع. جدّدها.", "The certificate has expired. Renew it."), true
	case "4164":
		return software("التوقيع لا يحتوي على شهادة الموقّع.", "The signer certificate is missing from the signature."), true
	}
	return text{}, false
}
