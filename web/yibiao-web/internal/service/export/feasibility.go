package export

// FeasibilityReport contains the project fields and switches for native Word front and back matter.
type FeasibilityReport struct {
	IncludeCover            bool   `json:"includeCover"`
	IncludePreparationNotes bool   `json:"includePreparationNotes"`
	IncludeAppendixTables   bool   `json:"includeAppendixTables"`
	ProjectName             string `json:"projectName"`
	Industry                string `json:"industry"`
	ConstructionUnit        string `json:"constructionUnit"`
	PreparationUnit         string `json:"preparationUnit"`
	SecurityLevel           string `json:"securityLevel"`
	DocumentCode            string `json:"documentCode"`
	PublicationMonth        string `json:"publicationMonth"`
	Location                string `json:"location"`
	ConstructionContent     string `json:"constructionContent"`
	ConstructionPeriodYears string `json:"constructionPeriodYears"`
	OperationPeriodYears    string `json:"operationPeriodYears"`
	TotalInvestment         string `json:"totalInvestment"`
	FundingSource           string `json:"fundingSource"`
}
